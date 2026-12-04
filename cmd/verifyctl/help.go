package main

import (
	"encoding/json"
	"io"
)

// commandInfo 是 --help-json 对外输出用的数据传输对象。
// 它排除 Run 函数指针（函数无法序列化），并补上人可读的 description 字段。
type commandInfo struct {
	Name            string  `json:"name"`
	Description     string  `json:"description"`
	Path            string  `json:"path"`
	Method          string  `json:"method"`
	Params          []Param `json:"params"`
	SideEffect      string  `json:"side_effect"`
	ConfirmRequired bool    `json:"confirm_required"`
	// ConfirmHint 是机器可读的确认门槛提示（v4.8.7）：脚本/AI 消费 --help-json 时
	// 不必再翻文档就知道要不要 --yes / --confirm-token。全局参数本身（--yes/--url 等）
	// 不在命令清单里，由 verifyctl --help 文本输出与技能文档覆盖。
	ConfirmHint string `json:"confirm_hint,omitempty"`
	// 以下为传输声明，供调用方/AI 自描述：哪些参数走 URL 路径段、哪些非 GET 也走查询串、是否 multipart 上传。
	PathParams  []string `json:"path_params,omitempty"`
	QueryParams []string `json:"query_params,omitempty"`
	Multipart   bool     `json:"multipart,omitempty"`
}

// newCommandInfo 由注册项生成自描述条目；description 暂用方法+接口兜底，
// 待后续任务补独立文案时只需改这里。
func newCommandInfo(cmd Command) commandInfo {
	info := commandInfo{
		Name:            cmd.Name,
		Description:     cmd.Method + " " + cmd.Path,
		Path:            cmd.Path,
		Method:          cmd.Method,
		Params:          cmd.Params,
		SideEffect:      cmd.SideEffect,
		ConfirmRequired: cmd.Confirm,
		PathParams:      cmd.PathParams,
		QueryParams:     cmd.QueryParams,
		Multipart:       cmd.Multipart,
	}
	switch cmd.SideEffect {
	case "write", "trigger":
		// 默认 dry-run，加 --yes 才真发请求。
		info.ConfirmHint = "默认 dry-run，加全局参数 --yes 才真发请求"
	case "destructive":
		// 双门槛：先 dry-run 拿 confirm_token，再 --yes --confirm-token 回填。
		info.ConfirmHint = "双门槛：先 dry-run 拿 confirm_token（10–20 分钟有效），再 --yes --confirm-token 回填执行"
	}
	return info
}

// writeCommandList 输出全量命令清单 JSON，供脚本在 --help-json 下自描述。
// 只输出注册项的元数据，不序列化 Run 函数指针，也不回显令牌。
func writeCommandList(w io.Writer) error {
	list := make([]commandInfo, 0, len(Commands))
	for _, cmd := range Commands {
		list = append(list, newCommandInfo(cmd))
	}
	return json.NewEncoder(w).Encode(list)
}

// writeCommandDetail 输出单条命令的 JSON 自描述，字段与命令清单一致。
func writeCommandDetail(w io.Writer, cmd Command) error {
	return json.NewEncoder(w).Encode(newCommandInfo(cmd))
}
