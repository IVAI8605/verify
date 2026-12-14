// v4.5.0：首次使用引导。三步把「选范围 → 扫描 → 看结果并隔离」串起来，
// 只讲主路径，高级选项留给向导里的「高级模式」。
// 状态存 localStorage；设置页可随时重新打开（重新打开不算首次，不会改标记）。
// v4.8.8：引导标记绑定服务端实例 ID——干净机重装（数据目录清空）后 ID 变化，
// 标记自动失效，引导重新出现；老配置升级 ID 稳定，不打扰。
let ONBOARD_KEY = 'verify.onboarded';
function setOnboardInstance(id){
  ONBOARD_KEY = id ? ('verify.onboarded.' + id) : 'verify.onboarded';
}
let onboardStep = 0;

/**
 * 引导步骤：`primary` 是「主操作按钮」的 [文案, 回调]，回调用元组下标取用，
 * 所以这里显式标注类型，避免 tsc 把 `primary[1]` 推断成不可调用的联合类型。
 * 每步：`jumpsPage` 表示这个主按钮会跳到别的页面（要顺手关掉遮罩并记「已看过」）；
 * 不跳页的（如第 1 步选目录）保持引导可见，用户才能接着看下一步。
 * @type {{ title: string, body: () => string, primary: [string, () => void], jumpsPage?: boolean }[]}
 */
const ONBOARD_STEPS = [
  {
    title: '先选要扫描的文件夹',
    body: () => `
      <p>查重只扫你授权的目录，不会碰其它盘。第一次用建议先选一两个卷试水，确认结果后再扩范围。</p>
      <ul class="onboard-list">
        <li><b>先授权</b>：飞牛「系统设置 → 应用 → 查重助手」里把要查的文件夹授权给本应用。没授权的在选择器里带锁，点不进去。</li>
        <li><b>再添加</b>：点下面「选择扫描文件夹」直接选（和设置页那个选择器是同一个），选完当场生效，不用再去保存。</li>
        <li><b>授权时选「读写」</b>：只读的文件夹能扫描，但「移入隔离区 / 健康清理」会失败——移走文件需要写权限。</li>
      </ul>
      <p class="hint">没授权的目录在选择器里带锁，选不了。在这里选完当场生效，不用再去设置页保存。</p>`,
    // v4.9.17：直接弹目录操作栏（复用设置页那个选择器），不再跳设置页——
    // 设置页信息多，新用户进去常常找不到「扫描目录」在哪。
    // 选完目录仍留在引导里（主按钮不跳页），用户可以接着看第 2 步或再选一个
    primary: ['选择扫描文件夹', () => { openDirPicker('scan', '', (S.status && S.status.config && S.status.config.volumes) || [], 'onboardingScan'); }],
    jumpsPage: false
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
    primary: ['现在新建查重', () => { openWizard(); }],
    jumpsPage: true
  },
  {
    title: '看结果，删除先入隔离区',
    body: () => `
      <p>扫描完成后会自动进入结果页：左侧是分组，右侧是文件与预览。默认只显示主操作，导出、移动、繁简转换在「更多操作」里。</p>
      <ul class="onboard-list">
        <li><b>先看「可释放」</b>：概览只把精确重复算进可释放空间，同名单独列。</li>
        <li><b>隔离而不是直接删</b>：勾选后「移入隔离区」，随时能恢复；确认无误再到隔离区永久删除。</li>
        <li><b>留一份再删</b>：每组会标出建议保留的那份，批量处理前先抽查一两组。</li>
        <li><b>以后再扫描</b>：备份盘、系统目录这类不想查的，加进「排除」；绝对不能动的（如家庭照片原盘）标成「保护」，隔离和删除都会跳过。两个清单都在「设置 → 路径与安全」。</li>
      </ul>
      <p class="hint">想再看一遍引导：设置 → 页面顶部「重新查看新手引导」。</p>`,
    primary: ['去看结果', () => switchTab('results')],
    jumpsPage: true
  }
];

function onboardDone(){
  try { return localStorage.getItem(ONBOARD_KEY) === '1'; } catch(e) { return true; }
}

function markOnboardDone(){
  try { localStorage.setItem(ONBOARD_KEY, '1'); } catch(e) {}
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
  // v4.10.3：只按「本实例是否看过」判断。
  //
  // 去掉了 v4.9.10 的「空配置补弹」（扫描目录为空就再弹一次整套引导）：
  // 概览空态已经有「添加扫描目录」按钮、设置页也有「重新查看新手引导」入口，
  // 老用户把自己配的空目录清掉后再被塞一整遍三步引导，打扰大于帮助（2026-12-14 核对）。
  //
  // 时机也提前：原来延迟 600ms 是为了躲开登录/状态刷新，但实测用户常在这 600ms 里已经点进
  // 某个页面，引导再盖上来很突兀。改成下一帧就弹——此时 S.status 已就绪，不会抢渲染。
  if (onboardDone()) return;
  requestAnimationFrame(() => {
    if (!onboardDone()) openOnboarding(false);
  });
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
    // v4.10.3：只有「会跳到别的页面」的主动作才关遮罩（v4.5.3 的规则）。
    //
    // 之前不分步骤一律 closeOnboarding()，而 markOnboardDone() 只在最后一步调用——
    // 结果：新用户在引导第 1 步点「选择扫描文件夹」（正是引导引导他点的那个按钮），
    // 遮罩关了、标记没写，下次打开又弹一遍同样的引导。这是「引导太多」的主因（2026-12-14 核对）。
    if (step && step.jumpsPage) {
      closeOnboarding();
      markOnboardDone();   // 已经进主流程了，别再拿同一套引导拦第二次
    }
    if (onboardStep >= ONBOARD_STEPS.length - 1) markOnboardDone();
    if (step && step.primary) { step.primary[1](); }
  }
});
