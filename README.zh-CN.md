# SubShare

[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![LinuxDO Community](https://img.shields.io/badge/LinuxDO-Community-FFB003?style=flat-square&labelColor=1C1C1C)](https://linux.do)

[English](README.md) | 简体中文

SubShare 是一套共享订阅网关系统，由 **Go 服务端（内嵌 React 管理控制台）** 与两个可独立安装的客户端（**CLI/TUI** 与 **Desktop 桌面端**）组成。CLI 和 Desktop 共用 `internal/core` Go 核心库，均在各自进程内直接调用，桌面端内置前端资源，无需额外安装 CLI、后台守护进程或开放本地 HTTP 控制端口。

**[客户端使用与技术栈指南](docs/CLIENTS.md)** · [服务端 API](docs/API.md) · [网关策略](docs/GATEWAY.md) · [计费与结算](docs/BILLING.md) · [遥测规范化](docs/TELEMETRY.md) · [Web 控制台状态](docs/FRONTEND_STATUS.md) · [第三方依赖许可](docs/DEPENDENCIES.md)

## 客户端

| 程序 | 入口 | 技术栈 | 构建命令 |
| --- | --- | --- | --- |
| CLI / TUI | `cmd/subshare` | Go, Cobra, Bubble Tea v2, Bubbles v2, Huh v2, Lip Gloss v2 | `go build -o dist/cli/subshare ./cmd/subshare` |
| Desktop | `cmd/subshare-desktop` | Wails v3, React 19, TypeScript, shadcn/ui, Tailwind CSS 4 | `wails3 task desktop` |

构建 CLI 需要 Go 1.27.5；构建 Desktop 还需要 Wails CLI 3.1.0、Bun 1.4.5、Node 24 以及 [客户端构建指南](docs/CLIENTS.md#本地构建) 中列出的原生 WebView 依赖。运行 `wails3 task check` 可执行依赖检查、测试、Go vet、TypeScript 检查与 lint；运行 `wails3 task package` 可在 `dist/packages` 生成对应平台安装包。

先在服务端 `/ui/` 管理后台的 [API Keys 面板](web/src/panels/ApiKeysPanel.tsx) 创建 API Key。桌面端可在「概览」页填写服务器名称、HTTPS 根地址与 API Key；命令行运行登录命令并在隐藏提示中粘贴密钥：

```sh
subshare login --server https://gateway.example --name work
subshare profile list
subshare status --json
subshare balance
subshare requests --json
subshare billing
subshare models
subshare apps --json
subshare --app agy config get
subshare use local
subshare tui
```

### 交互式终端界面（`subshare tui`）

在交互式终端中运行 `subshare tui`（最小 64×18，推荐 120×38），即可打开与 Desktop 深色主题一致的全屏终端面板（支持 `--no-color` 与 `NO_COLOR`）：

- **7 个功能页面（数字键 `1`–`7`、`Tab` 或 `←` / `→` 切换）**：概览、使用统计（近 7/30 天真实账单净支出与模型分布）、请求记录（搜索、状态筛选、扣款与 Token 明细、取消活跃请求）、账单明细（钱包构成、流水搜索与分页）、服务器管理（添加、重新验证编辑、切换、移除）、环境与诊断（CLI 路径与候选探测、`agy` Shell Shim 与 RC 管理、脱敏诊断 JSON 导出、旧版及中断会话恢复）、模型目录（服务端公开目录与服务池可用凭证数）。
- **交互操作**：支持鼠标点击与滚轮、输入框光标移动与粘贴（`Tab` 切字段、`Ctrl+U` 清空、`Esc` 返回，API Key 始终隐藏）、`r` 刷新、`q` 退出。支持携可选参数让出终端运行原生 CLI，结束后按回车返回面板。
- **脚本集成**：非交互与管道场景继续使用上述子命令加 `--json --non-interactive`。

### 多会话并发与本地应用管理

CLI 和 Desktop 共享 `~/.subshare/profiles-v2.json` 中的服务器列表并使用系统密钥库保存 API Key，各自独立记住当前选中服务器。`subshare use local` 仅取消 CLI 的服务器选择；`subshare logout` 会同时移除两端的该服务器配置与已存密钥。

选中服务器后，原生 CLI 与 Antigravity 启动器会准备本地临时占位凭证并通过所选服务端转发受支持的请求。**CLI 与 TUI 不做单例限制，支持多会话并发运行**：临时凭证替换采用基于操作系统文件锁的引用计数机制，直到最后一个活跃会话退出后才按字节恢复原始凭证。本地模式则使用应用自身登录状态。运行中的会话始终固定使用启动时选中的服务器。

当前 [本地应用注册表](docs/CLIENTS.md#扩展本地应用) 包含 Antigravity（`agy`）。可通过 `subshare apps` 查看支持的应用列表，使用 `subshare --app agy run` 运行原生 CLI，使用 `subshare --app agy run-app` 启动图形应用。

## 服务端与管理后台

Go 服务端支持 **PostgreSQL** 和 **SQLite**，内置 API Key 管理、追加式钱包账本、官方价格快照与可恢复计费。内嵌管理后台位于 `/ui/`，基于 React 19、TypeScript、Tailwind CSS 4 和 shadcn/ui 构建。Go 依赖版本与校验和锁定在 `go.mod` 和 `go.sum` 中。

```sh
go mod verify
go build -o dist/subshare-server ./cmd/subshare-server
```

前端构建产物已跟踪在 `internal/web/dist` 并通过 `//go:embed` 内嵌进服务端二进制。修改前端代码后，需执行 `cd web && bun install --frozen-lockfile && npm run build`，提交重建后的静态资源，再重新编译 Go 服务端。运行时只需要 Go 二进制，不依赖 Node。

### SQLite 快速启动

建议在权限为 `0700` 的私有目录中运行，并在终端中初始化管理员密码（密码通过终端隐藏输入或单行标准输入提供，不接受命令行参数或环境变量传入）：

```sh
umask 077
mkdir -p .runtime
# 生成安装专属 AES-256 密钥环（0600 权限），用于加密存储上游凭证并启用网关转发
KEY_B64=$(openssl rand -base64 32)
printf '{"active":"k1","keys":{"k1":"%s"}}\n' "$KEY_B64" > .runtime/credential-keyring.json
chmod 600 .runtime/credential-keyring.json

export SUBSHARE_DB_DRIVER=sqlite
export SUBSHARE_DB_DSN="$PWD/.runtime/subshare.db"
export SUBSHARE_ORIGIN=http://127.0.0.1:8080
export SUBSHARE_SECURE_COOKIES=false  # 仅允许在回环 HTTP 开发环境设为 false
export SUBSHARE_REGISTRATION=true     # 默认为 false
export SUBSHARE_CREDENTIAL_KEY_FILE="$PWD/.runtime/credential-keyring.json"
./dist/subshare-server migrate
./dist/subshare-server bootstrap --username root
./dist/subshare-server serve
```

### PostgreSQL 部署

设置 `SUBSHARE_DB_DRIVER=postgres` 并从受保护文件或密钥管理服务加载 `SUBSHARE_DB_DSN`（切勿将含密码的 DSN 留在 Shell 历史或日志中），随后按相同顺序执行 `migrate`、`bootstrap --username root` 和 `serve`。服务启动前要求数据库已完成匹配版本的迁移与币种配置，不会自动迁移。PostgreSQL 使用 advisory lock 保护迁移；SQLite 使用 WAL、外键约束、busy timeout 和 immediate 写事务，仅适用于单进程部署。

数据库备份与恢复脚本位于 `scripts/backup-sqlite.sh`、`scripts/restore-sqlite.sh`、`scripts/backup-postgres.sh` 与 `scripts/restore-postgres.sh`。

### 环境变量配置

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SUBSHARE_DB_DRIVER` | `sqlite` | 数据库驱动：`sqlite` 或 `postgres` |
| `SUBSHARE_DB_DSN` | `subshare.db` | PostgreSQL DSN 或 SQLite 文件路径 |
| `SUBSHARE_LISTEN` | `127.0.0.1:8080` | HTTP 监听地址 |
| `SUBSHARE_ORIGIN` | `http://127.0.0.1:8080` | 精确的浏览器 Origin（不含路径） |
| `SUBSHARE_SECURE_COOKIES` | `true` | 仅在使用回环 `http://` Origin 时允许设为 `false` |
| `SUBSHARE_REGISTRATION` | `false` | 是否开放自助用户名/密码注册 |
| `SUBSHARE_CURRENCY` | `CNY` | 系统基础币种：`CNY` 或 `USD` |
| `SUBSHARE_CREDENTIAL_KEY_FILE` | *(未设置)* | 权限为 `0600` 的 AES-256 密钥环 JSON 文件路径；启用凭证、OAuth 与网关转发必需 |
| `SUBSHARE_AGY` | *(PATH 查找)* | 官方 `agy` CLI 可执行文件的绝对路径（用于 OAuth 登录、Token 续期与配额采集） |
| `SUBSHARE_OAUTH_STATE_DIR` | 系统临时目录下的私有子目录 | 隔离的原生 OAuth 临时 HOME 目录（需属服务用户且权限 `0700`） |
| `SUBSHARE_BROKER_STATE_DIR` | `subshare-broker-state` | 原生续期与配额采集 broker 状态目录 |
| `SUBSHARE_QUOTA_INTERVAL` | `10m` | 配额采集周期（支持 `1m`–`24h`） |
| `SUBSHARE_QUOTA_JITTER` | `0s` | 配额采集抖动时间（最大 `1h`） |

### 上游凭证与模型映射

1. 登录 `/ui/` 管理控制台（或通过服务端命令 `subshare-server credentials login` / `import-profile`）导入上游 Antigravity 账号并配置显式出口（`direct` / `http` / `https` / `socks5`）。
2. 服务端启动后会自动同步官方 `models.dev` 价格目录（也可在后台手动同步）。生产推理要求存在已验证的模型映射（或自定义价格/名称映射）与充足的钱包余额。
3. 管理员可在控制台为用户充值、管理计费分组倍率、配置模型白名单与配额分组绑定。

生产环境请在反向代理边缘启用 HTTPS 与 Secure Cookie，默认仅绑定回环地址。不启用 CORS，登录限流基于真实套接字 IP。`GET /healthz` 返回存活状态，`GET /readyz` 校验数据库、迁移版本、基础配置与默认计费组。收到 `SIGINT`/`SIGTERM` 后服务端进入排空状态，拒绝新请求并为活跃请求保留最多 10 秒收尾。

### 计费与财务模型

- 金额全部采用有符号 `int64` 纳单位（`1` 基础币种 = `10^9` nanos），API 中以十进制字符串序列化，杜绝浮点误差。
- 钱包调账支持幂等键（绑定操作人、目标用户、金额、币种与原因），余额变更、追加流水与审计日志原子提交。
- 可用余额 `available = posted − open_holds`；推理请求原子预留保守上限，流式响应逐事件落盘检查点，最终结算使用精确有理数并执行一次银行家舍入（half-even）。实际费用允许产生欠费，但欠费后阻止发起新推理。

### 测试

```sh
go test ./...
# 提供可销毁的 PostgreSQL 测试库 DSN，并强制执行 PostgreSQL 套件：
SUBSHARE_REQUIRE_POSTGRES=1 go test ./internal/store/... ./internal/wallet/... ./internal/httpapi/... -run TestPostgres -count=1
go test -race ./internal/wallet/... ./internal/auth/...
```

## Docker 部署

[deploy/subshare-compose.yml](deploy/subshare-compose.yml) 与 [deploy/Dockerfile](deploy/Dockerfile) 提供了 PostgreSQL 17 + SubShare 的独立容器化部署模板。数据库仅在私有 Compose 网络中可见，服务端默认绑定宿主机 `127.0.0.1:8080` 供反向代理提供 HTTPS 接入。数据库密码与凭证加密密钥环通过宿主机 `./secrets`（权限 `0600`）以只读方式挂载。

先编译 Linux/amd64 服务端二进制（`CGO_ENABLED=0 go build -trimpath -o dist/subshare-server ./cmd/subshare-server`），构建镜像并启动容器，首次安装执行一次 `migrate` 与 `bootstrap --username root`。请妥善离线备份数据库密码、凭证密钥环与数据库备份文件，切勿将密钥提交至仓库或将 PostgreSQL 端口暴露到公网。

## 安全与隐私边界

- **凭证保护**：客户端 API Key 仅存储在操作系统密钥库（macOS Keychain、Windows Credential Manager、Linux Secret Service），无明文文件回退；无头环境可通过 `--server` 与 `--key-stdin` 单次传入。服务端仅存储 API Key 的 SHA-256 哈希，上游 OAuth 凭证使用独立安装密钥环进行 AES-GCM 加密落盘。
- **状态隔离**：客户端配置目录权限为 `0700`（Windows 使用当前用户与 SYSTEM ACL）。原生网关会话在 `~/.subshare/native-runtime-<app>` 中以引用计数文件锁与操作日志协调临时凭证替换，并在最后一个活跃会话退出后按字节恢复原文件。
- **诊断与日志脱敏**：诊断导出采用严格白名单（仅含版本、平台、客户端类型、存储方式、应用 ID 与安装状态），且不覆盖已有文件（`O_EXCL`）。日志、错误响应与导出文件均不会包含 API Key、密码、DSN、上游 Token、用户 Prompt 或本机文件路径。

## 接口与详细文档

- [OpenAPI 规范](api/openapi.yaml)
- [服务端认证、钱包、配额与模型价格 API](docs/API.md)
- [网关转发与目标路由白名单策略](docs/GATEWAY.md)
- [可恢复推理计费与结算协议](docs/BILLING.md)
- [遥测规范化策略](docs/TELEMETRY.md)
- [Web 控制台能力说明](docs/FRONTEND_STATUS.md)
- [客户端完整使用与技术栈指南](docs/CLIENTS.md)
- [第三方依赖与许可清单](docs/DEPENDENCIES.md)

## 开源协议

本项目采用 [MIT License](LICENSE) 开源。
