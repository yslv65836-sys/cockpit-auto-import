# Cockpit Auto Import 完整使用与反代接入指南

本文面向 Windows 用户，完整覆盖两条工作流：

1. 使用 `账号--密码--2FA` 配合 **Cockpit Auto Import** 自动批量导入 ChatGPT / Codex 账号，并在授权失效时自动重导。
2. 单独使用 **Cockpit Tools** 手动导入账号，并将已入库的账号池开启为本地 API 反代服务，供 Codex CLI、Cursor 或其他 OpenAI 兼容客户端调用。

---

## 一、全链路工作原理

```mermaid
flowchart LR
    A["准备凭据<br/>账号--密码--2FA"] --> B["Cockpit Auto Import<br/>Windows DPAPI 加密存储"]
    B --> C["拉起 Cockpit Tools<br/>WebView2 调试端口 9223"]
    C --> D["调用本机 Chrome / Edge<br/>独立临时配置目录完成 OAuth + 2FA"]
    D --> E["回传本地 OAuth 回调<br/>写入 Cockpit 账号池"]
    E --> F["Cockpit Tools API 服务<br/>本地 /v1 多账号轮换反代"]
    F --> G["Codex CLI / Cursor / Chat 客户端"]
    E -. 定时巡检发现授权失效 .-> B
```

---

## 二、准备环境与软件下载

运行前请确认 Windows 10/11（64 位）电脑已具备以下软件，**无需安装 Python、Node.js 或 Go**：

| 软件 | 获取方式 | 作用 |
| :--- | :--- | :--- |
| **Cockpit Tools** | [GitHub Releases 官方下载](https://github.com/jlcodes99/cockpit-tools/releases) | 管理 ChatGPT / Codex 账号池，并提供本地 API 反代服务 |
| **Cockpit Auto Import** | [本项目 Releases 下载](https://github.com/yslv65836-sys/cockpit-auto-import/releases) | 单文件便携工具，负责自动登录、2FA 填充与授权失效自动重导 |
| **Chrome 或 Edge** | 系统自带 Edge，或安装 Chrome | 供自动登录时以隔离临时目录打开 OpenAI OAuth 授权页 |
| **WebView2 Runtime** | Windows 10/11 通常已预装；缺失时安装 [微软官方运行时](https://developer.microsoft.com/microsoft-edge/webview2/) | 承载桌面端窗口渲染 |

> **代理软件注意事项**：如果电脑开启了代理工具，请确保 `127.0.0.1` 和 `localhost` 走直连规则。如果本地回环流量被代理劫持，OAuth 回调地址与 Cockpit 本地反代端口都会连接失败。

---

## 三、方式一：使用 `账号--密码--2FA` 全自动批量导入

适合手头有一批 `邮箱--密码--2FA密钥` 账号、希望一键批量入库并在后续自动维护登录态的场景。

### 第 1 步：启动程序并确认 Cockpit 连接状态

双击运行 `cockpit-auto-import.exe`。程序会自动探测本机安装的 `cockpit-tools.exe` 与 `cockpit-cli-bundled.exe`，顶部状态栏显示 **Cockpit 已就绪** 或 **Cockpit 已连接** 即表示识别成功。

![主界面账号队列与状态总览](./images/01-main-queue.png)

如果顶部显示「未找到 Cockpit」，点击右上角 **设置**，在抽屉中手动选择 `cockpit-tools.exe` 与 `cockpit-cli-bundled.exe` 的位置并保存。

![设置抽屉与定时自动重导配置](./images/03-settings-drawer.png)

### 第 2 步：导入 `账号--密码--2FA` 凭据

点击 **添加账号**，在弹窗中按每行一条粘贴账号凭据，点击 **保存并加入队列**。

![添加账号凭据弹窗](./images/02-add-accounts.png)

支持的分隔符如下：

```text
demo1@example.com--YourPass123!--JBSWY3DPEHPK3PXP
demo2@example.com---AnotherPass456---KRSXG5CTMVRXEZLU
demo3@example.com----AnotherPass789----MZXW6YTBOI
demo4@example.com|SimplePass123|JBSWY3DPEHPK3PXP
demo5@example.com--PasswordOnlyNo2FA
```

- 没有开启 2FA 的账号可直接省略第三段。
- 以 `#` 开头的注释行会自动跳过；重复邮箱会覆盖更新已有凭据。
- 所有密码与 2FA 密钥通过 Windows 原生 DPAPI 加密存储在 `%APPDATA%\cockpit-auto-import\vault.enc`，不会明文落盘，也不会上传到任何服务器。

### 第 3 步：执行自动导入

1. 点击 **开始导入**。
2. 首次执行时，如果 Cockpit Tools 当前未开启调试端口，工具会自动以 `--remote-debugging-port=9223` 重启一次 Cockpit Tools。
3. 随后程序会逐个启动独立临时目录的 Chrome 或 Edge，在后台自动填写邮箱、密码、离线计算 6 位 TOTP 验证码并确认授权，拦截本地回调后提交给 Cockpit Tools 完成入库。
4. 可随时切换到 **运行日志** 标签查看实时步骤；任务执行期间点击 **停止** 可随时中断。

### 第 4 步：开启授权失效自动重导

OpenAI 长期会话偶尔会出现服务端撤销授权的情况，在 Cockpit Tools 卡片上会提示「授权异常」。

- **手动一键修复**：点击顶部 **检测并重导异常**，程序会通过 `cockpit-cli-bundled.exe` 扫描异常账号，并自动取出本地加密凭据重新完成 OAuth 登录。
- **后台定时巡检**：打开右上角 **自动重导** 开关，或在 **设置** 中调整巡检间隔（默认 30 分钟），程序会在后台自动发现并修复异常账号。
- **封禁账号识别**：如果 OpenAI 返回账号已停用或已删除，程序会直接将其标记为 **已封禁** 并停止重试，可点击 **清理封禁** 一键移除。

---

## 四、方式二：单独使用 Cockpit Tools 手动导入账号

如果只有一两个账号、或者不希望保存本地密码与 2FA 密钥，可以直接在 Cockpit Tools 内完成手动导入。

### 1. 网页 OAuth 授权登录

1. 打开 **Cockpit Tools**，切换到 **Codex** 账号管理页面。
2. 点击页面上的 **添加账号 / OAuth 登录** 按钮，软件会自动拉起默认浏览器打开 OpenAI 授权页面。
3. 在浏览器中手动输入邮箱、密码与 2FA 验证码并点击同意授权。
4. 授权完成后页面会跳转到 `localhost` 回调地址，Cockpit Tools 自动接管回调并在界面中新增该账号卡片。

### 2. JSON 凭据文件批量导入

如果你已经有从其他设备导出的账号 JSON 文件或备份包：

1. 在 Cockpit Tools 的账号列表右上角点击 **导入**。
2. 选择单个或多个 `.json` 凭据文件（或导出的 `accounts.json`）。
3. 导入成功后账号会直接出现在列表中，且不会覆盖你当前正在激活使用的主账号。

---

## 五、在 Cockpit Tools 中开启本地 API 反代

将账号导入 Cockpit Tools 后，可以把多个账号统一汇聚为本地 OpenAI 兼容的 `/v1` API 服务，实现自动轮换、限流切换与统一调用。

```mermaid
flowchart LR
    C1["Codex CLI"] --> P["Cockpit Tools 本地 API 服务<br/>http://127.0.0.1:端口/v1"]
    C2["Cursor / IDE 插件"] --> P
    C3["OpenAI 兼容聊天客户端"] --> P
    P --> A1["账号 A · 额度充足"]
    P --> A2["账号 B · 备用轮换"]
    P -. 触发 429 限流自动切换 .-> A2
```

### 第 1 步：将账号加入 API 服务池

1. 打开 Cockpit Tools 的 **Codex** 账号列表。
2. 在需要参与反代的账号卡片顶部，点击 **添加至 API 服务**。
3. 建议至少添加 2 个以上正常可用的账号，这样当单个账号触发 5 小时或周配额上限时，反代引擎可以自动无缝切到下一个可用账号。
4. 如果需要按账号区分网络出口，可点击卡片上的 **代理** 按钮为单个账号绑定独立上游代理。

### 第 2 步：启动本地 API 服务并查看连接参数

1. 在 Cockpit Tools 左侧导航栏进入 **API 服务 / 本地反代** 页面。
2. 确认监听地址为 `127.0.0.1`（仅本机访问最安全）及监听端口，点击 **启动服务**。
3. 在该页面复制以下两项信息：
   - **Base URL**：通常形如 `http://127.0.0.1:<端口>/v1`（以 Cockpit Tools 界面实际显示为准）
   - **API Key**：页面中生成的本地访问密钥

### 第 3 步：在客户端中配置调用

#### 1. 通用 OpenAI 兼容客户端（Cherry Studio、ChatBox、NextChat、Cursor 等）

在客户端的模型供应商设置中选择 **OpenAI 兼容**，填入：

- **API 地址**：`http://127.0.0.1:<端口>/v1`
- **API Key**：Cockpit Tools API 服务页面显示的密钥
- **模型名称**：填写账号当前可用的 Codex / GPT 模型 ID

#### 2. 终端快速连通性测试

用 `curl` 验证本地反代是否正常工作：

```bash
curl http://127.0.0.1:<端口>/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer <你的本地API_KEY>" \
  -d '{
    "model": "gpt-5-codex",
    "messages": [{"role": "user", "content": "Hello"}]
  }'
```

收到正常的 JSON 对话响应即表示本地反代链路已全部打通。

#### 3. 环境变量方式接入命令行工具

在 PowerShell 中设置：

```powershell
$env:OPENAI_BASE_URL = "http://127.0.0.1:<端口>/v1"
$env:OPENAI_API_KEY  = "<你的本地API_KEY>"
```

之后启动支持 OpenAI 兼容接口的命令行或开发工具即可直接复用 Cockpit Tools 的账号池。

---

## 六、常见问题排查

| 现象 | 原因 | 解决方法 |
| :--- | :--- | :--- |
| **顶部一直显示「未找到 Cockpit」** | Cockpit Tools 安装在非默认目录 | 点击右上角「设置」，手动选择 `cockpit-tools.exe` 与 `cockpit-cli-bundled.exe` |
| **登录到最后一步回调超时** | 代理软件劫持了 `localhost` / `127.0.0.1` | 在代理客户端的绕过规则中加入 `127.0.0.1` 与 `localhost` |
| **提示「检测到人机验证」或「要求手机验证」** | 当前节点风控较高或账号需首次短信验证 | 更换干净网络节点，或在浏览器手动完成验证后重试 |
| **2FA 一直提示验证码无效** | 本机系统时间偏差超过 30 秒，或密钥复制不完整 | 在 Windows 时间设置中点击「立即同步」，并核对 Base32 密钥 |
| **状态显示「已封禁」** | OpenAI 返回该账号已停用或删除 | 该账号无法再通过重导恢复，点击「清理封禁」移除即可 |
| **本地反代返回 401 或连接被拒绝** | API 服务未启动，或 API Key 与端口填写有误 | 回到 Cockpit Tools 的 API 服务页确认服务处于运行状态并核对端口与密钥 |
