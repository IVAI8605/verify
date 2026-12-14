// v4.5.0：首次使用引导。三步把「选范围 → 扫描 → 看结果并隔离」串起来，
// 只讲主路径，高级选项留给向导里的「高级模式」。
// 状态存 localStorage；设置页可随时重新打开（重新打开不算首次，不会改标记）。
// v4.8.8：引导标记绑定服务端实例 ID——干净机重装（数据目录清空）后 ID 变化，
// 标记自动失效，引导重新出现；老配置升级 ID 稳定，不打扰。
let ONBOARD_KEY = 'verify.onboarded';
// v4.9.10：另一个键记「空配置补弹」——扫描目录为空时，即使本实例已看过引导也再弹一次。
// 场景：重装时没勾删数据（实例 ID 不变，正式引导不再触发），但用户从没配置过扫描目录，
// 打开就是空白页，既没引导也不知道下一步（2026-12-12 用户实测反馈）。
let ONBOARD_EMPTY_KEY = 'verify.onboarded-empty';
function setOnboardInstance(id){
  ONBOARD_KEY = id ? ('verify.onboarded.' + id) : 'verify.onboarded';
  ONBOARD_EMPTY_KEY = id ? ('verify.onboarded-empty.' + id) : 'verify.onboarded-empty';
}
let onboardStep = 0;

/**
 * 引导步骤：`primary` 是「主操作按钮」的 [文案, 回调]，回调用元组下标取用，
 * 所以这里显式标注类型，避免 tsc 把 `primary[1]` 推断成不可调用的联合类型。
 * @type {{ title: string, body: () => string, primary: [string, () => void] }[]}
 */
const ONBOARD_STEPS = [
  {
    title: '先选要扫描的文件夹',
    body: () => `
      <p>查重只扫你授权的目录，不会碰其它盘。第一次用建议先选一两个卷试水，确认结果后再扩范围。</p>
      <ul class="onboard-list">
        <li><b>先授权</b>：飞牛「系统设置 → 应用 → 查重助手」里把要查的文件夹授权给本应用；没授权的目录在选择器里会带锁，扫不进去。</li>
        <li><b>要读写权限</b>：隔离区建在<b>每个扫描根目录下</b>（同卷移动，快且不跨盘），所以扫描根必须可写。只给了读权限的目录能扫描，但「移入隔离区 / 健康清理」会失败（移走文件需要文件夹可写）。把目录加进来时如果它只读，会当场提示你。想让清理功能可用，授权时请选<b>读写</b>。</li>
        <li><b>添加扫描范围</b>：点下面「选择扫描文件夹」直接打开目录选择框（和「设置 → 路径与安全」里那个是同一个），勾选已授权的目录即可；也可以在里面粘贴完整路径。</li>
        <li><b>排除目录</b>：备份盘、回收站、系统目录这类不必查的，加进排除清单。</li>
        <li><b>保护目录</b>：绝对不想被误删的（如家庭照片原盘），标成「保护」，隔离和删除都会跳过。</li>
      </ul>
      <p class="hint">没授权的目录在选择器里带锁，选不了。在这里选完当场生效，不用再去设置页保存。</p>`,
    // v4.9.17：直接弹目录操作栏（复用设置页那个选择器），不再跳设置页——
    // 设置页信息多，新用户进去常常找不到「扫描目录」在哪。
    primary: ['选择扫描文件夹', () => { openDirPicker('scan', '', (S.status && S.status.config && S.status.config.volumes) || [], 'onboardingScan'); }]
  },
  {
    title: '开始一次查重',
    body: () => `
      <p>点右上角「新建查重」。第一步默认显示上次的设置；如果不是<b>精确重复 + 同名文件</b>，点「用推荐组合」即可一键切到最常用的组合，再选文件夹开始。</p>
      <ul class="onboard-list">
        <li><b>精确重复</b>：内容逐字节一致，可以放心处理，删除先进隔离区。</li>
        <li><b>同名文件</b>：只是名字一样，内容不一定相同 —— 它只帮你整理，不要当成重复直接删。</li>
        <li>相似视频 / 相同片头 / 相似图片 / 重复音频在向导「高级模式」里按需打开。</li>
      </ul>
      <p class="hint">扫描中可以暂停或停止；硬盘休眠友好开启时，后台任务会主动让路。</p>`,
    primary: ['现在新建查重', () => { closeOnboarding(); openWizard(); }]
  },
  {
    title: '看结果，删除先入隔离区',
    body: () => `
      <p>扫描完成后会自动进入结果页：左侧是分组，右侧是文件与预览。默认只显示主操作，导出、移动、繁简转换在「更多操作」里。</p>
      <ul class="onboard-list">
        <li><b>先看「可释放」</b>：概览只把精确重复算进可释放空间，同名单独列。</li>
        <li><b>隔离而不是直接删</b>：勾选后「移入隔离区」，随时能恢复；确认无误再到隔离区永久删除。</li>
        <li><b>留一份再删</b>：每组会标出建议保留的那份，批量处理前先抽查一两组。</li>
      </ul>
      <p class="hint">想再看一遍引导：设置 → 页面顶部「重新查看新手引导」。</p>`,
    primary: ['去看结果', () => switchTab('results')]
  }
];

function onboardDone(){
  try { return localStorage.getItem(ONBOARD_KEY) === '1'; } catch(e) { return true; }
}

function markOnboardDone(){
  try { localStorage.setItem(ONBOARD_KEY, '1'); } catch(e) {}
  markEmptyOnboardDone();
}

// emptyOnboardDone 表示「空配置补弹」已经弹过并被关掉/走完，之后不再打扰。
function emptyOnboardDone(){
  try { return localStorage.getItem(ONBOARD_EMPTY_KEY) === '1'; } catch(e) { return true; }
}

function markEmptyOnboardDone(){
  try { localStorage.setItem(ONBOARD_EMPTY_KEY, '1'); } catch(e) {}
}

function renderOnboarding(){
  const box = $('onboard');
  if (!box) return;
  const step = ONBOARD_STEPS[onboardStep] || ONBOARD_STEPS[0];
  const dots = ONBOARD_STEPS.map((_, i) => `<i class="${i === onboardStep ? 'on' : ''}"></i>`).join('');
  if ($('onboardDots')) $('onboardDots').innerHTML = dots;
  const body = $('onboardBody');
  if (body) body.innerHTML = `<h2 id="onboardTitle">${esc(step.title)}</h2>${step.body()}${step.primary
    ? `<p class="onboard-primary"><button class="btn" data-act="onboard-primary">${esc(step.primary[0])}</button></p>`
    : ''}`;
  const prev = box.querySelector('[data-act="onboard-prev"]');
  if (prev) prev.style.visibility = onboardStep === 0 ? 'hidden' : '';
  const next = box.querySelector('[data-act="onboard-next"]');
  if (next) next.textContent = onboardStep === ONBOARD_STEPS.length - 1 ? '开始使用' : '下一步';
  box.hidden = false;
  box.classList.add('show');
  document.body.classList.add('onboard-open');
}

function openOnboarding(fromStart){
  onboardStep = 0;
  if (fromStart) markOnboardDone();
  renderOnboarding();
}

function closeOnboarding(){
  const box = $('onboard');
  if (box) { box.hidden = true; box.classList.remove('show'); }
  document.body.classList.remove('onboard-open');
}

function onboardNext(){
  const step = ONBOARD_STEPS[onboardStep];
  if (onboardStep >= ONBOARD_STEPS.length - 1) { markOnboardDone(); closeOnboarding(); return; }
  onboardStep += 1;
  renderOnboarding();
  // 第二步的「现在新建查重」是主动作，其余步骤下一步只翻页
  if (step && step.primary && onboardStep === ONBOARD_STEPS.length - 1) { /* 保持翻页 */ }
}

function onboardPrev(){
  if (onboardStep > 0) { onboardStep -= 1; renderOnboarding(); }
}

function maybeShowOnboarding(){
  const vols = ((S.status && S.status.config && S.status.config.volumes) || []);
  // 两种情况要弹：① 本实例还没看过正式引导；② 还没配置扫描目录且没被补弹过。
  const fresh = !onboardDone();
  const empty = vols.length === 0 && !emptyOnboardDone();
  if (!fresh && !empty) return;
  // 首屏稳定后再弹，避免和登录/状态刷新抢渲染
  setTimeout(() => {
    if (!onboardDone() || (empty && !emptyOnboardDone())) openOnboarding(false);
  }, 600);
}

document.addEventListener('click', (e) => {
  const el = e.target.closest('[data-act]');
  if (!el) return;
  const act = el.dataset.act;
  if (act === 'onboard-next') { e.preventDefault(); onboardNext(); }
  else if (act === 'onboard-prev') { e.preventDefault(); onboardPrev(); }
  else if (act === 'onboard-skip') { e.preventDefault(); markOnboardDone(); closeOnboarding(); }
  else if (act === 'onboard-restart') { e.preventDefault(); openOnboarding(true); }
  else if (act === 'onboard-primary') {
    e.preventDefault();
    const step = ONBOARD_STEPS[onboardStep];
    // v4.5.3：主动作会跳到别的页面，先关掉遮罩，否则按钮点了像没反应、页面被挡住。
    closeOnboarding();
    if (onboardStep >= ONBOARD_STEPS.length - 1) markOnboardDone();
    if (step && step.primary) { step.primary[1](); }
  }
});
