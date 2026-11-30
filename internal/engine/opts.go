package engine

// OpOptions 单次操作的临时选项（v4.6.0）。
type OpOptions struct {
	// AllowHardlink 本次操作放行硬链接文件（覆盖配置里的 skip）。
	AllowHardlink bool
}

// OpOption 修改 OpOptions 的函数式选项。
type OpOption func(*OpOptions)

// WithAllowHardlink 声明本次操作放行硬链接。
func WithAllowHardlink() OpOption {
	return func(o *OpOptions) { o.AllowHardlink = true }
}

// opOptions 合并单次请求选项与配置，优先级：请求 true > 配置 allow > 默认 false。
func (e *Engine) opOptions(opts []OpOption) OpOptions {
	var o OpOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	// 请求已放行则保持；否则看配置是否放行；都不满足则维持 false。
	if o.AllowHardlink {
		return o
	}
	if e.cfg.Get().HardlinkPolicy == "allow" {
		o.AllowHardlink = true
	}
	return o
}
