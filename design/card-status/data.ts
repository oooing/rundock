export const states = [
  { value: 'running', label: '运行中' },
  { value: 'starting', label: '启动中' },
  { value: 'stopping', label: '停止中' },
  { value: 'stopped', label: '已停止' },
  { value: 'failed', label: '失败' },
] as const

export type State = typeof states[number]['value']

export const designs = [
  { id: 'transport', label: '播放与方块', note: '三角表示运行，方块表示停止。' },
  { id: 'arrows', label: '方向箭头', note: '运行向前，启动向上，停止向下。' },
  { id: 'switch', label: '开关拨片', note: '开、关和切换中，用位置区分。' },
  { id: 'lamps', label: '三格指示灯', note: '亮起、逐格启动、逐格熄灭。' },
  { id: 'server', label: '服务机箱', note: '服务本体配合工作灯，偏工具风格。' },
  { id: 'wave', label: '活动波形', note: '运行时起伏，停止后归于平线。' },
  { id: 'segments', label: '环形刻度', note: '用八段刻度与中心符号组合状态。' },
  { id: 'diamond', label: '菱形印记', note: '几何轮廓与中心符号，偏图案化。' },
  { id: 'badge', label: '实心徽记', note: '勾号、方块、叉号，强调结果识别。' },
  { id: 'cloud-check', label: '轮廓确认', note: '静态圆圈勾，运行状态一眼可见。' },
  { id: 'material-ring', label: '圆环与实点', note: '运行是实点，等待才转动。' },
  { id: 'dock-dot', label: '图标下方圆点', note: '把状态收在项目图标下，保持安静。' },
  { id: 'material-line', label: '短线与滑轨', note: '运行是短线，启停是滑动轨迹。' },
  { id: 'presence-corner', label: '图标角落圆点', note: '状态贴近项目图标，不占右侧空间。' },
  { id: 'status-label', label: '符号与短文字', note: '图形和文字一起表达，不必猜含义。' },
  { id: 'apple-solid', label: 'Apple · 服务状态点', note: '小圆点与文字并排，状态独立放在右侧。' },
  { id: 'apple-neutral', label: 'Apple · 图标下方指示', note: '圆点放在图标下，状态说明跟随项目名。' },
  { id: 'meta-solid', label: 'Meta · 符号状态点', note: '颜色只留在小圆点里，搭配明确的符号。' },
  { id: 'meta-quiet', label: 'Meta · 标题下方状态', note: '把状态收进标题区，异常时再强调文字。' },
  { id: 'fusion-compact', label: '阿里 Fusion · 图标角标', note: '状态贴在项目图标右下角，不另占一块。' },
  { id: 'fusion-split', label: '阿里 Fusion · 行内图标', note: '符号与状态文字直接排版，保持轻巧。' },
] as const

export type Variant = typeof designs[number]['id']

export const brandLabelVariants: readonly Variant[] = [
  'apple-solid', 'apple-neutral', 'meta-solid', 'meta-quiet', 'fusion-compact', 'fusion-split',
]

export const designReferences: Partial<Record<Variant, { title: string; url: string; adaptation: string }>> = {
  'cloud-check': {
    title: 'Google Cloud · Service Health',
    url: 'https://status.cloud.google.com/',
    adaptation: '借鉴服务可用的轮廓勾；此处只表示运行，不等于通过健康检查。',
  },
  'material-ring': {
    title: 'Google Material · Progress indicators',
    url: 'https://m3.material.io/components/progress-indicators/overview',
    adaptation: '借鉴等待时的圆形进度；实点与停止符号为本演示补充。',
  },
  'dock-dot': {
    title: 'Apple · Dock 指示器',
    url: 'https://support.apple.com/guide/mac-help/change-desktop-dock-settings-mchlp1119/mac',
    adaptation: '借鉴已打开应用下方的小圆点；启停和失败标识为本演示补充。',
  },
  'material-line': {
    title: 'Google Material · Progress indicators',
    url: 'https://m3.material.io/components/progress-indicators/overview',
    adaptation: '借鉴不确定进度的滑动条；运行短线为本演示补充，不代表进度百分比。',
  },
  'presence-corner': {
    title: 'Meta · Messenger 在线状态',
    url: 'https://www.facebook.com/help/448141485230424',
    adaptation: '仅借鉴图标旁的圆点位置；原产品表示人的在线活动，不是服务健康。',
  },
  'status-label': {
    title: 'W3C · WCAG 1.4.1 颜色使用',
    url: 'https://www.w3.org/WAI/WCAG22/Understanding/use-of-color.html',
    adaptation: '按不单靠颜色传达信息的原则设计；这是本演示方案，不是官方图标。',
  },
  'apple-solid': {
    title: 'Apple · System Status',
    url: 'https://www.apple.com/support/systemstatus/',
    adaptation: '参考官方服务列表的圆点与文字；启停、停止、失败图形为本演示补充。',
  },
  'apple-neutral': {
    title: 'Apple · Dock 指示器',
    url: 'https://support.apple.com/guide/mac-help/change-desktop-dock-settings-mchlp1119/mac',
    adaptation: '参考已打开应用下方的小圆点；补充可见状态文字与启停、失败标记。',
  },
  'meta-solid': {
    title: 'Meta Astryx · StatusDot',
    url: 'https://astryx.atmeta.com/components/StatusDot',
    adaptation: '参考支持内嵌图标的状态点，并配可见文字；五种服务状态由本演示适配。',
  },
  'meta-quiet': {
    title: 'Meta Astryx · StatusDot',
    url: 'https://astryx.atmeta.com/components/StatusDot',
    adaptation: '参考小状态点与文字搭配；放在项目名下方是本演示的布局适配。',
  },
  'fusion-compact': {
    title: '阿里 Fusion · Badge 圆点',
    url: 'https://fusion.design/pc/component/badge?themeid=2',
    adaptation: '借鉴官方圆点角标位置；原组件表示通知，此处适配为服务状态。',
  },
  'fusion-split': {
    title: '阿里 Fusion · Badge 自定义内容',
    url: 'https://fusion.design/pc/component/badge?themeid=2',
    adaptation: '参考透明背景的自定义图标；行内布局和五种状态为本演示适配。',
  },
}
