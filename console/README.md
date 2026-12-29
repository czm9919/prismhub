# PrismHub 用户控制台（前端演示骨架）

这是 PrismHub 自研 AI 模型网关的**用户控制台前端演示骨架**。品牌标语：一个请求，多条路径。

- 纯静态：原生 HTML / CSS / JavaScript，无框架、无 CDN、无外部依赖。
- 可直接双击 `index.html` 打开（`file://` 协议可用），无需构建工具、无需后端。
- 所有数据均为本地模拟数据（mock），所有操作按钮仅弹出「演示环境，操作已记录」提示，不会真正修改任何数据。
- 视觉风格复用官网 `../website/assets/css/style.css` 的深色棱镜主题与配色变量，Logo 来自 `../brand/png/prismhub-logo-64.png`。

## 如何预览

直接双击 `index.html` 即可。

也可用 Chrome 无头模式截图验证：

```bash
"/c/Program Files/Google/Chrome/Application/chrome.exe" --headless=new --disable-gpu --no-sandbox --hide-scrollbars --window-size=1440,900 --screenshot=<绝对路径>/preview.png "file:///<绝对路径>/index.html"
```

首屏截图见 `preview.png`。

## 页面清单

采用 hash 路由（`#/xxx`），左侧菜单切换，窄屏下折叠为顶部横向菜单：

| 路由 | 页面 | 主要内容 |
| --- | --- | --- |
| `#/dashboard` | 仪表盘 | License 数 / 活跃节点 / 插件数 / 本月调用量四张统计卡 + 最近事件 + 网关运行状态 |
| `#/licenses` | License 管理 | 授权表格（lic_id / SKU / 节点数 / 到期 / 状态 / 操作）、冻结、续期、离线激活弹窗 |
| `#/nodes` | 节点管理 | 节点卡片（在线/离线、版本、最后心跳、延迟）及详情/重启/移除操作 |
| `#/plugins` | 插件管理 | 已装插件卡片（版本、状态、启用开关、回滚） |
| `#/orders` | 订单与支付 | 订单表格（订单号、商品、金额、支付方式、日期、状态） |
| `#/team` | 团队与权限 | 成员表格、角色下拉、邀请与移除 |
| `#/notifications` | 通知设置 | Gotify / 邮件 / QQ 开关与配置项 |
| `#/settings` | 系统设置 | API 地址、日志级别、License 公钥、密钥轮换提示 |

## 目录结构

```
console/
├── index.html              # 单页应用外壳：侧边栏 + 顶栏 + 主内容区
├── preview.png             # 首屏渲染截图
├── README.md
└── assets/
    ├── css/console.css     # 控制台布局、表格、卡片、表单、状态标签、响应式
    ├── js/console.js       # hash 路由、mock 数据、视图模板、交互与 toast
    └── img/prismhub-logo-64.png
```

## 后续如何接 Cloud API

当前 `console.js` 中所有视图由 `MOCK` 对象渲染，操作按钮统一走 `data-toast` 演示提示。接入真实后端时建议：

1. 在 `assets/js/console.js` 顶部新增统一的 API 请求层（如 `api.get/post`），基础地址从系统设置的 `API 地址` 读取。
2. 用接口返回替换 `MOCK.stats / licenses / nodes / plugins / orders / members` 等数据，并在 `render()` 中改为异步加载（先渲染骨架或加载态）。
3. 将每个 `data-toast` 按钮替换为真实调用：License 冻结/续期/离线激活、节点重启、插件开关与回滚、订单详情、成员角色变更、通知设置保存、密钥轮换等，对应后端接口。
4. 增加登录态与鉴权：顶栏用户头像占位替换为真实用户信息，未登录时跳转到登录页。
5. 错误处理统一转为 toast 或内联错误提示；列表增加分页、筛选与搜索。
6. 部署时可将本目录作为静态站点托管，与 Cloud API 分离部署，通过 CORS / 反向代理打通。
