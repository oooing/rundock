# 运行状态设计参考

核对日期：2026-12-09。范围：官方公开文档与网页界面，不包含安装各品牌原生软件的实测。

## 已核对的来源

| 来源 | 官方表达的含义 | 可用于 RunDock 的部分 | 不应照搬的含义 |
| --- | --- | --- | --- |
| [Google Cloud Service Health](https://status.cloud.google.com/) | 当前页面用轮廓圆圈勾标识 Available，并配合状态说明 | 稳定图形、状态图例 | 服务可用不等于进程存在；没有健康检查时不能宣称健康 |
| [Google Material 3：Progress indicators](https://m3.material.io/components/progress-indicators/overview) | 圆形和线形进度指示器表达处理过程；同类过程保持一致 | 启动、停止等尚未完成的操作可用等待动效 | 持续运行的服务不是一直加载；不知道进度时不编造百分比 |
| [Apple：桌面与程序坞设置](https://support.apple.com/guide/mac-help/change-desktop-dock-settings-mchlp1119/mac) | 开启指示器时，已打开 App 的图标下方显示小圆点 | 安静、贴近项目图标的运行标记 | 已打开不意味着服务地址已就绪 |
| [Meta：Facebook 和 Messenger 在线状态](https://www.facebook.com/help/448141485230424) | 绿点、最近上线时间表示人或主页的在线活动，显示可能有延迟 | 图标角落的状态点位置 | 人的在线活动不是后台服务健康，更不能推导端口归属 |
| [W3C WCAG 2.2：1.4.1 Use of Color](https://www.w3.org/WAI/WCAG22/Understanding/use-of-color.html) | 不只依靠颜色传达信息；需要其他可见提示 | 同时提供形状、位置或文字差异 | 单有读屏标签不能代替可见的非颜色提示 |

## 本次新增的六款

1. 轮廓确认：参考 Google Cloud 的稳定轮廓勾，启停图形为本演示补充。
2. 圆环与实点：借用 Material 的等待圆环，运行时改为静态实点。
3. 图标下方圆点：参考 Apple Dock 的位置；停止时空心点、启停和失败标记是演示适配。
4. 短线与滑轨：借用 Material 的不确定进度条；静态短线表示运行，不代表完成比例。
5. 图标角落圆点：参考 Meta 的位置；空心、方向、方块和叉号由本演示补齐。
6. 符号与短文字：根据 WCAG 非颜色提示原则设计，始终显示明确状态文字。

这些是有来源的适配方案，不是三家公司发布的统一五状态图标集。原有九款保留；尚未接入正式卡片或真实运行判断。

所有新增设计在运行时无循环动画。启停动效服从静态预览与系统减少动态效果设置，停止和失败以不同形状表达。

## 第二轮：Apple、Meta、阿里各两款

用户否定上一轮浅色底框后，继续追加六款，已有十五款不替换。新增设计位于 `#brand-labels`。

### 本轮核对

- [Apple System Status](https://www.apple.com/support/systemstatus/)：内置浏览器实际页面显示中性背景上的绿色圆点与服务名称，图例明确标注 Available。借用视觉位置与信号形式，不将进程运行等同于健康检查通过。
- [Apple HIG Color](https://developer.apple.com/design/human-interface-guidelines/color)：官方文档要求颜色语义一致、提供形状或文字替代，并谨慎使用背景强调色。本轮实色胶囊是遵循这些原则的 Web 适配，不是原生 Apple 状态组件或 Liquid Glass 的复刻。
- [Meta Astryx Badge](https://astryx.atmeta.com/components/Badge)：官方页面及示例已实际查看。状态徽记采用紧凑圆角、实心语义色；页面建议少用徽记，常见正常状态可以低调，失败与需要处理的状态再强调。暗色示例中的 Success 底色实测为 `rgb(100, 175, 76)`、文字为 `rgb(17, 17, 17)`。这里保留其基本比例和色彩方向，并换成 RunDock 状态文案。
- [Alibaba Fusion Tag](https://fusion.design/pc/component/tag?themeid=2)：已核对官方页面的彩色标签演示及代码，包含 `normal`、`primary` 两种强度，支持预设及自定义颜色、图标与多种尺寸。本轮紧凑色签参考 normal；双色分区是组合两种强度的设计延伸，原组件没有宣称提供这个分区变体。
- Fusion 是阿里巴巴的设计系统；检索到的 Ant Design 明确署名 Ant Group，本轮未将其当作 Alibaba Fusion 的来源。

### 六款与适配边界

| 名称 | 借鉴点 | 本演示新增 |
| --- | --- | --- |
| Apple · 实色胶囊 | 强调底色、高对比符号、少量重点 | 静态胶囊容器与五种状态 |
| Apple · 白底状态灯 | 中性背景、独立圆形状态灯 | 白底容器、启停与失败图形 |
| Meta · 紧凑徽记 | Astryx 状态徽记比例、实心语义色 | 中文状态、启停等待图形 |
| Meta · 异常优先 | 常见状态低调、异常状态强调 | 在卡片内采用局部中性色底，等待和失败使用强调底色 |
| 阿里 Fusion · 紧凑色签 | normal 标签的小圆角、边框、彩色底 | 图形、状态文案及文字对比调整 |
| 阿里 Fusion · 双色分区 | normal 与 primary 两种视觉强度 | 左侧符号实色区与右侧中性文字区 |

本轮未安装第三方组件库。Fusion 与 Astryx 都是 React 组件体系，当前预览为 Vue，因而复用项目现有 Vue 卡片、UiIcon 与状态切换逻辑，仅新增演示样式。六款均为只读状态标识，操作入口仍在卡片按钮处。

验证：Vue 类型检查通过；在本地开发版与内置浏览器核对全部五种状态、粉色和深色卡片底、静态预览。两种背景下新增标签的文字对比最低为 5.08:1，卡片高度保持 300px，无水平溢出。

## 第三轮：去掉按钮式外观（当前最后六款）

替换第二轮最后六款的视觉设计，前十五款继续保留作比较。状态整体不再带胶囊、底板、边框或阴影；颜色集中到圆点、符号和异常文字。

- Apple 服务状态点：按 System Status 的圆点与文字形式排在卡片右侧。
- Apple 图标下方指示：按 Dock 的位置在项目图标下方放点，并在项目名下显示状态文字。
- Meta 符号状态点：参考 [Astryx StatusDot](https://astryx.atmeta.com/components/StatusDot) 支持图标的状态点，仅小圆点有实色。
- Meta 标题下方状态：按 StatusDot 与可见文字配合的要求，将状态排在标题下方，失败文字才加强。
- 阿里 Fusion 图标角标：参考 [Badge 圆点](https://fusion.design/pc/component/badge?themeid=2) 的附着位置，将通知语义适配为服务状态。
- 阿里 Fusion 行内图标：参考 Badge 自定义图标示例的透明背景，直接排布图形和文字。

官方页面与示例已在前一轮调研中通过内置浏览器查看。这里借鉴的是形态与布局；五种服务状态及卡片组合仍是 RunDock 演示设计，并非这些品牌提供的统一五状态组件。

本次验证：Vue 类型检查通过；本地内置浏览器中六款的五种状态文案一致，启停时六个操作按钮禁用，其他状态可用；卡片高度均为 300px，无水平溢出。粉色运行、深色失败已截图检查，浅黄色运行已检查；静态预览关闭全部六个等待动画。浏览器控制台没有错误。只修改 design/card-status 预览文件。
