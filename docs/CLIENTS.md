# SubShare 客户端

CLI 和 Desktop 可以独立安装。只想使用桌面端时，解压本机平台的 Desktop 包并打开 SubShare 即可。Windows 版使用系统 WebView2，macOS 使用 WKWebView，Linux 使用 GTK 4 和 WebKitGTK 6。桌面程序内置前端资源，运行时无须安装 Node、Bun 或 `subshare` 命令。

## 首次使用

1. 在 SubShare 服务端的 `/ui/` 控制台创建自己的 API Key。
2. 在桌面端「概览」填写服务器名称、根地址和 API Key。命令行可以运行 `subshare login --name work --server https://gateway.example`，按提示输入密钥。
3. 一端保存后，另一端可以直接从服务器列表选择 `work`。桌面端会在重新获得焦点时刷新列表，窗口活跃时也会定期同步。需要立即同步时点击右上角刷新。
4. 客户端的余额、请求和账单来自选中的 SubShare 服务器。选择服务器后，「启动应用」和 `subshare run` 会临时配置原生凭证，并通过该服务器转发受支持的请求。选择「本地模式」则使用原生登录与网络设置。原生程序需单独安装。

服务器地址仅允许 HTTPS 根地址。开发时可使用 `http://127.0.0.1:8080` 等回环地址。名称支持 1 到 80 个英文字母、数字、点、下划线和短横线，`local`、`.`、`..` 为保留名称。

### 两个客户端怎样共享状态

| 操作 | CLI | Desktop |
| --- | --- | --- |
| CLI 首次保存 `work` | 选中 `work` | 列表新增 `work`，当前选择不变 |
| Desktop 新增 `home` | 仍选中 `work` | 选中 `home` |
| CLI 执行 `use local` | 切换到本地，保留服务器 | 仍选中 `home` |
| 编辑已保存的 `home` | 下次使用时读取新配置 | 使用更新后的配置 |
| 任一端删除 `home` | 从列表移除，若正选中则回到本地 | 同步移除，若正选中则回到本地 |

`logout` 会删除当前 CLI 选中的服务器和保存的密钥。只想临时断开时使用 `use local`。删除本机记录不会吊销服务端 API Key。需要吊销时使用控制台。

## 原生应用怎样连接服务器

选择 `test` 等已保存服务器后启动 AGY，程序会先验证该账户，再启动仅监听回环地址的 HTTPS 代理。API Key 只用于访问选中的 SubShare 服务端。当前凭证会先备份，临时写入无外部权限的本地占位凭证，原生请求由代理转发到该服务器。无需把 SubShare API Key 输入 AGY 的 Google 登录窗口。

正在运行的 AGY 会固定使用启动时的服务器。切换列表中的服务器只影响下一次启动。如 AGY 已从原生图标或其它进程启动，请先关闭，再从 SubShare 启动。运行模式、实际服务器、网关请求次数和最近响应在「环境与诊断」里显示。

图形应用的运行进程独立于启动器窗口，退出启动器不会中断正在运行的服务器会话。AGY 关闭后，本地代理退出，原凭证按字节恢复。原来没有凭证时移除本次创建的占位文件。后台进程异常退出留下的记录，会在下次启动前恢复，也可在「环境与诊断」点击「恢复上次运行」，或运行 `subshare recover-native --apply`。若文件被原生登录或其它程序修改，保留备份并报告冲突。

CLI 和 Desktop 共用用户目录下 `.subshare/native-runtime-agy` 中的引用计数会话锁与恢复记录。CLI 与 TUI 支持多会话并发运行，不做单例限制：多个网关会话共享同一占位凭证，直到最后一个活跃会话退出后才按字节恢复原凭证；不同 `--state-dir` 目录也可安全协作而不相互覆盖原始备份。模型与计费仍取决于服务端配置，登录成功并不代表某个模型已经配置价格或可以生成。

## 旧客户端已卸载，如何恢复本地模式

在「概览」点击「恢复本地模式」，或打开「环境与诊断」。如果检测到旧版遗留状态，选择「恢复本地模式」并确认「备份并恢复」。无需下载旧客户端，也无需登录服务器。

桌面端和 CLI 都可以处理同一个配置目录。命令行先预览，确认后使用 `--apply`。

```sh
subshare recover-local
subshare recover-local --apply
```

恢复会把旧版 `state.json` 的原始内容保存在同目录的 `legacy-state-*.json.bak`，然后将旧版选择设为本地。新版的服务器选择、应用路径、密钥库和旧登录备份都会保留。再次执行不会创建重复备份。如果旧客户端在确认前修改了状态，请刷新再确认。

默认配置目录下，若旧记录和本机文件都匹配旧版固定的无效占位内容，恢复会将该占位文件移至同目录的 `.subshare-retired-*.bak`。其它内容保持原样。使用独立的 `--state-dir` 时，恢复仅处理该目录内的旧状态。如需登录原生应用，请使用应用自身的登录入口。

「重新连接服务器」独立于本地恢复。旧版服务器文件会保留，客户端不会自动导入旧密钥。需要使用服务器时，点击「重新连接服务器」，输入服务器信息和自己的 API Key。

## CLI

```sh
subshare login --name work --server https://gateway.example
subshare profile list
subshare use work
subshare status --json
subshare balance
subshare requests --json
subshare billing
subshare billing --before 100
subshare billing ATTEMPT_ID
subshare models
subshare apps --json
subshare --app agy detect
subshare --app agy config get
subshare --app agy doctor --json
subshare tui
```

| 用途 | 命令与选项 |
| --- | --- |
| 管理服务器 | `login` 和 `profile add` 均要求 `--name` 与 `--server`，更新同名配置时加 `--replace`。使用 `profile list --json` 获取配置列表 |
| 选择 | `use [NAME]`、`profile use [NAME]`。交互终端省略名称时显示选择器 |
| 移除 | `profile remove NAME`、`logout` |
| 账户 | `balance` 查询余额，`models` 查询服务端公开的模型目录 |
| 请求 | `requests` 获取最近最多 100 条记录。`cancel ATTEMPT_ID` 向服务端提交取消申请，最终状态以刷新结果为准 |
| 账单 | `billing` 查看流水，`--before` 传上一页返回的游标。`billing ATTEMPT_ID` 查看该请求的预留、实际扣款及结算记录 |
| 本地应用 | `apps [--json]` 列出当前版本支持的应用及 CLI、桌面能力。`--app ID` 选择本次操作的应用，省略时使用目录第一项，当前为 `agy` |
| 程序路径 | `config get`、`config set cli-path PATH`、`config set app-path PATH`、`config clear KEY`、`config reset`。重置仅影响所选应用 |
| 原生程序 | `run [ARGS...]`、`run-app [--foreground\|--detach] [ARGS...]`。图形应用默认独立启动。全局选项放在子命令之前，子命令后的参数传给原生程序 |
| 可选 Shell 集成 | `shim status`、`shim install`、`shim repair`、`shim remove`。`shim shell-rc preview SHELL` 可预览调整，`apply` 和 `remove` 显式写入或删除托管区块 |
| 其他 | `completion bash\|zsh\|fish\|powershell`、`version`、`--help` |

`subshare tui` 需要交互式终端（至少 64 列、18 行，推荐 120 列、38 行），默认使用 Desktop 深色主题配色并遵守 `--no-color` 与 `NO_COLOR`。支持鼠标点击、滚轮、输入框光标移动与粘贴，数字键 `1` 到 `7` 或 Tab/左右方向键切页，`r` 刷新，`q` 退出。输入时 Tab 切换字段、左右键移动光标、Ctrl+U 清空、Esc 返回；API Key 始终隐藏。界面退出时会取消并等待后台查询结束。

| TUI 页面 | 功能 |
| --- | --- |
| 概览 | 账户、可用余额、最近请求与详情入口、消费趋势、待恢复状态提示；可携带可选参数让出终端运行原生 CLI，结束后按回车返回界面 |
| 使用统计 | 近 7/30 天真实账单净支出（自动加载最多 5 页）、按次数降序的请求模型分布；退款抵减支出，仅计算 `billing:` 流水 |
| 请求记录 | 搜索模型或请求 ID、状态筛选、详情、预留/扣款与结算 Token（含思考 Token）；列表与详情页均支持确认后取消活跃请求 |
| 账单明细 | 可用/账面/冻结金额、已加载流水搜索、加载下一页；当前时间窗未覆盖完整时明确提示 |
| 服务器 | 添加、重新验证并编辑、选择和移除（显示关联账户名）；移除前确认，与 Desktop 共用系统密钥库 |
| 环境与诊断 | 按 `--app ID` 选择适配器，修改 CLI 路径、使用探测候选或恢复自动探测、管理 agy Shell Shim 与 Shell RC 配置、导出脱敏 JSON、预览并确认旧版恢复与中断会话恢复 |
| 模型目录 | 查看并搜索所选服务器公开的模型，展示服务池可用凭证数 |

服务器页面的键盘快捷键为 `a` 添加、`e` 编辑、`x` 移除、上下方向键选择、Enter 切换；请求页使用 `/` 搜索、`f` 切换状态、Enter 查看详情、`c` 取消；账单与统计页 `n` 加载更多；诊断页 `p` 修改路径、`u` 恢复旧版本地状态。窗口重新获得焦点时会静默刷新账户（仅在服务器切换时重置详情与列表状态）；未打开表单、详情或手动翻页时会定期刷新数据。GUI 应用启动、托盘和开机启动在 Desktop 中管理。

例如，`subshare --app agy run --version` 把 `--version` 交给原生 CLI。`subshare --app agy run-app` 启动图形程序。`run-agy`、`run-agy-app` 和 `shim` 固定用于 Antigravity。指定未知应用或未提供的能力时命令会返回错误。`apps` 只读取内置目录，`detect` 才检查安装情况。

Windows 会搜索 `agy.exe`、npm 的 `agy.cmd` 和批处理入口；`.cmd` 与 `.bat` 通过系统 PowerShell 启动，并保留传入参数。macOS 会搜索 Homebrew、用户安装目录、npm、Bun、Volta 和 nvm 的常见位置。两端都可以在诊断中选择探测到的候选路径，或用 `config set cli-path PATH` 指定路径。

脚本建议显式使用 `--json --non-interactive`。成功退出码为 0，运行失败为 1，参数错误通常为 2，原生子进程透传其退出码。诊断写入标准错误。`--quiet`、`--no-color`、`--verbose` 可控制输出。`status`、`balance` 和 `requests` 在重定向输出时自动使用 JSON。金额以字符串形式的纳单位返回，1 个货币单位等于 1,000,000,000 纳单位。

登录会尝试保存密钥。无可用系统密钥库的环境可以给单次账户命令同时传入 `--server` 和 `--key-stdin`，从可信的标准输入读取一行密钥，跳过保存。

```sh
# 在交互终端运行时隐藏输入。自动化调用可由密钥管理工具通过管道提供标准输入。
subshare balance --server https://gateway.example --key-stdin --json
```

## Desktop

- 「概览」提供原生应用启动、运行状态、余额、消费趋势和最近请求。未登录时可独立启动本地程序。当前版本只注册 Antigravity。支持多款图形应用时，点击「概览」或「环境与诊断」的应用名即可切换，选择会保存在本机。仅提供 CLI 的应用不会出现在桌面列表。
- 「使用统计」按本地日期展示近 7 天或 30 天的净消费。仅计算原因以 `billing:` 开头的流水，退款抵减支出。自动加载最多 5 页，未覆盖全部日期时会标明范围并提供加载入口。模型分布和模型目录分别来自最近请求及服务端公开目录，目录为空时不会填入示例模型。
- 「请求记录」支持按模型、请求 ID、状态筛选，详情页展示预留金额、结算和 Token 数量。取消运行中请求前需要确认。
- 「账单明细」支持分页和搜索已加载的流水。金额展示和合计使用 `BigInt`，仅图表坐标转换为浮点数。
- 「服务器」管理共享的服务器列表。编辑需要重新验证 API Key。切换账户会清除旧账户的详情与查询缓存。
- 「环境与诊断」用于调整应用路径和导出 JSON。导出仅含所选应用 ID、版本、平台、安装及运行状态等字段，不含路径、服务器、用户名、请求内容或密钥，已有文件不会被覆盖。
- 「设置」提供中文和英文、深色和浅色或跟随系统、开机启动和关闭到托盘。开机启动须主动开启。默认关闭窗口后驻留托盘，可从托盘或设置退出。再次启动相同配置目录的程序会唤回已有窗口。

## 技术栈和代码边界

| 层 | 实现 | 主要职责 |
| --- | --- | --- |
| [共享核心](../internal/core) | Go 1.27.5、`net/http`、`context`、`encoding/json`、`slog`、Lumberjack、go-keyring、privatefs | 账户 API、状态与锁、密钥存储、程序发现与生命周期 |
| [CLI](../internal/cli) | Cobra、Bubble Tea v2、Bubbles v2、Huh v2、Lip Gloss v2、`x/term` | 参数、交互式 TUI、标准输入输出、退出码、Shell 集成 |
| [桌面服务](../internal/desktop) | [Wails v3.1.0 入口](../cmd/subshare-desktop)、Go 服务、生成的 TypeScript 接口、事件 | 文件选择、托盘、单实例、开机启动、诊断导出 |
| [桌面视图](../desktop/frontend) | React 19、TypeScript、Vite 8、Tailwind CSS 4、shadcn/ui、Radix UI、Lucide、Gravity UI Icons | 表单、导航、弹窗、数据表、主题 |
| 交互与数据 | React Router、Zustand、TanStack Query 和 Table、React Hook Form、Zod、Recharts、date-fns、i18next、Motion、Sonner | 本地交互、账户缓存、校验、图表、国际化、提示 |
| 测试和构建 | Go test、httptest、Vitest、Testing Library、Playwright、ESLint、Prettier、Bun、Wails Task、GitHub Actions | 单元测试、界面流程、打包、依赖检查 |

两个入口分别是 `cmd/subshare` 与 `cmd/subshare-desktop`。两者在各自进程中调用 `internal/core`。没有本地控制端口，也不依赖另一个客户端或预先安装的后台服务。服务器模式的图形应用由本程序启动独立的运行进程，负责本地代理与退出后的凭证恢复。桌面端仅通过绑定调用列出的服务方法，`native:state` 事件推送运行状态。修改 Go 服务签名后运行 `wails3 task bindings`，提交生成的 `desktop/frontend/bindings`。组件源文件在 `desktop/frontend/src/components/ui`，shadcn 配置在 `components.json`。

管理后台仍使用 `web/` 和服务端内嵌的 `internal/web/dist`，与桌面项目的构建目录和依赖锁文件分开。

### 扩展本地应用

[应用目录和接口](../internal/core/targets/registry.go) 由 Go 代码在启动时注册。应用 ID 只标识本地软件。服务器配置决定账户数据的来源，`/api/models` 决定可见的模型目录。三者分别管理，切换应用不会切换账户，已经运行的应用保持启动时的服务器选择。

1. 在 `internal/core/targets/<package>` 建立适配器包，参考 [Antigravity](../internal/core/targets/antigravity/application.go)。选择一个以小写字母开头、仅含小写字母、数字和短横线的稳定 ID，长度上限 48。重复 ID、未知 ID 和空能力会被拒绝。
2. 命令行程序实现 `targets.Executable` 的 `Detect`、`Validate` 和 `Resolve`。图形程序实现 `targets.DesktopExecutable`，增加 `RunningPIDs`。图形探测只检查安装元数据。路径解析返回已验证的可执行文件路径，参数由启动器独立传入。应用专属安装位置、环境变量和版本规则留在适配器内。
3. 在 [core.Open](../internal/core/core.go) 的内置目录加入 `targets.Adapter`，只填写已支持的入口。通用 CLI 命令、Wails 列表和 shadcn/ui 切换菜单会读取目录。新应用不继承 Antigravity 的 Shell 集成和凭证策略。需要服务器模式时，在对应入口实现 `targets.GatewayExecutable`，提供协议 ID、凭证相对路径和占位模板。协议适配器负责目标接口白名单和服务端协议，不能直接复用其它应用的登录格式。每款图形应用分别拥有启动锁、运行状态和按 `app_id` 区分的事件与查询缓存。
4. 用 `core.Options.Applications` 注入测试目录，覆盖单端能力、未知 ID、并发修改路径和快速切换。可参考 [Go 测试替身](../internal/testsupport/clienttest/application.go) 与 [Playwright 场景](../desktop/frontend/e2e/desktop.spec.ts)。运行 `wails3 task check` 和 `wails3 task e2e`。

例如，后续可以先为 Claude Code 注册仅有 CLI 能力的适配器，再单独验证 Claude Desktop 的安装和进程识别。若要通过官方 API 提供 Claude 模型，需在服务端单独实现授权、协议、用量和计费，客户端通过服务器模型目录展示可用项。当前版本未实现上述 Claude 接入。

## 本地存储

目录优先级为 `--state-dir DIR`、`SUBSHARE_STATE_DIR`、当前用户目录下的 `.subshare`。同一台机器上，两端需要使用同一个用户和同一目录才能共享列表。Unix 目录应为 0700，Windows 使用当前用户与 SYSTEM 的访问控制。

| 存储位置 | 内容 |
| --- | --- |
| `profiles-v2.json` | 服务器名称、地址、显示名、随机密钥引用、`cli` 和 `desktop` 各自的默认选择 |
| 系统密钥库 | Windows Credential Manager、macOS Keychain、Linux Secret Service。密钥按目录和服务器隔离，密钥库不可用时拒绝明文回退 |
| `desktop.json` | 当前图形应用 ID、界面主题、语言、关闭到托盘 |
| `.subshare/native-runtime-agy`（用户目录下） | 两端共用的引用计数会话锁目录、凭证原始备份、恢复记录和进程内代理证书。API Key 不写入这些文件 |
| `targets.json` | 按应用保存 `<id>_cli_path` 和 `<id>_app_path`。Antigravity 路径可由 `SUBSHARE_AGY` 与 `SUBSHARE_AGY_APP` 覆盖 |
| `cli.log`、`desktop.log` | 本地操作日志，单文件 2 MiB，保留两个轮转文件，最长 7 天 |

每台设备首次连接时需要输入自己的 API Key。复制 JSON 文件不会迁移系统密钥库条目。

## 本地构建

只构建 CLI 时使用 Go 1.27.5 即可。Windows 产物文件名加 `.exe` 后缀。

```sh
go mod verify
go build -trimpath -o dist/cli/subshare ./cmd/subshare
go test ./internal/core/... ./internal/cli/... ./internal/native ./internal/privatefs ./cmd/subshare
```

桌面开发环境使用 Go 1.27.5、Bun 1.4.5、Node 24 和 Wails CLI 3.1.0。确保 `go env GOPATH` 下的 `bin` 目录在 PATH 中。Windows 需要 WebView2 和系统 `tar.exe`，macOS 需要 Xcode Command Line Tools，Ubuntu 24.04 可安装 `build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev libx11-dev`。

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
wails3 task check
wails3 task desktop
wails3 task package
```

`wails3 task dev` 使用 `.runtime/desktop-dev` 的隔离配置和本机 Vite 服务。`wails3 task e2e` 用独立测试桥运行界面流程，不访问真实账户、不更改开机启动。未安装浏览器时在 `desktop/frontend` 目录运行 `bunx playwright install chromium`。Windows 开发环境也可直接使用已安装的 Chrome。

```sh
# 可选，使用测试密钥验证系统密钥库，并在测试结束时清理临时条目
SUBSHARE_TEST_SYSTEM_KEYRING=1 go test -count=1 ./internal/core -run TestSystemKeyringRoundTrip
```

[依赖测试](../desktop/architecture_test.go) 使用 `go list -deps` 防止两端互相引用。`wails3 task package` 会重新生成绑定、安装锁定依赖、构建前端和当前系统的发布包。桌面可执行文件在 `dist/desktop`，归档在 `dist/packages`。Windows 使用 ZIP，macOS 使用本机架构的应用包和临时签名，Linux 使用 tar.gz。正式分发如需 Windows 代码签名或 Apple 公证，应在发布前另行配置。

[发布工作流](../.github/workflows/release.yml) 由版本标签或手动指定标签触发。CLI 在没有前端工具的任务中交叉编译 Windows、macOS、Linux 的 amd64 与 arm64 版本。Desktop 在各系统的原生 runner 上构建并检查。最后生成并校验 SHA256SUMS.txt。
