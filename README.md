# Cockpit Auto Import

面向 Windows 的轻量级单文件桌面工具，用于将 `账号--密码--2FA` 批量自动登录并导入 [**Cockpit Tools**](https://github.com/jlcodes99/cockpit-tools/releases)，并在账号授权失效时自动重新导入。

> **图文教程**：[完整使用、手动导入与 Cockpit Tools 本地 API 反代指南](./docs/GUIDE.md)

- **单文件便携**：基于 Go + Wails 2 编译为单个 `.exe`，不依赖 Python、Node.js 或额外浏览器内核。
- **自动隔离登录**：调用本机已安装的 Chrome 或 Edge，每个账号使用独立临时配置目录完成 OAuth 登录，结束后自动销毁临时目录。
- **离线 2FA 自动填充**：内置 RFC 6238 TOTP 生成器，临近 30 秒刷新周期时自动等待下一周期再提交。
- **授权异常自动重导**：支持手动一键检测和后台定时巡检，发现 Cockpit 中授权失效的账号后自动使用本地凭据重新导入。
- **封禁状态识别**：识别 OpenAI 已停用或已删除的账号，自动标记并停止无效重试。
- **本地加密保存**：所有密码与 2FA 密钥均通过 Windows DPAPI 绑定当前系统用户加密保存在本地，不明文落盘，不上传任何服务器。

---

## 运行前需要哪些软件

终端用户直接下载 Release 中的 `cockpit-auto-import.exe` 即可运行，**不需要**安装 Python、Node.js、Go 或 Playwright。只需要确保电脑具备以下环境：

| 软件 / 环境 | 是否必需 | 说明 |
| :--- | :--- | :--- |
| **Windows 10 / 11（64 位）** | 必需 | 仅支持 Windows。系统默认自带 WebView2；若使用精简版系统导致窗口打不开，安装微软官方 [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/) 即可。 |
| **Cockpit Tools** | 必需 | 需提前安装 Cockpit Tools 桌面端（官方下载：[GitHub Releases](https://github.com/jlcodes99/cockpit-tools/releases)），且安装目录内包含 `cockpit-tools.exe` 与 `cockpit-cli-bundled.exe`。程序启动时会自动探测路径，若未识别可在右上角「设置」中手动选择。 |
| **Microsoft Edge 或 Google Chrome** | 必需 | 用于执行 OpenAI OAuth 登录流程。Windows 10/11 已预装 Edge，无需额外安装；如果本机装有 Chrome，程序会优先使用 Chrome，也可在「设置」中手动指定。 |
| **可访问 OpenAI 的网络环境** | 必需 | 本机浏览器需能正常打开 `auth.openai.com`。如果使用代理工具，请确保 `127.0.0.1` 与 `localhost` 直连不被代理劫持，否则 OAuth 本地回调与 Cockpit 调试端口会连接失败。 |

> 本工具不包含短信接码功能。如果某个账号在登录时被 OpenAI 强制要求手机号验证或触发 Cloudflare 人机校验，程序会将其标记为「待人工」并继续处理后续账号。

---

## 快速上手

1. 从 [Releases](https://github.com/yslv65836-sys/cockpit-auto-import/releases) 页面下载 `cockpit-auto-import.exe`，放到任意目录双击打开。
2. 确认顶部状态标签显示 **Cockpit 已就绪** 或 **Cockpit 已连接**。若显示「未找到 Cockpit」，点击右上角「设置」手动选择 `cockpit-tools.exe`。
3. 点击「添加账号」，按每行一个粘贴账号凭据，支持以下分隔符：

```text
user1@example.com--your_password--YOUR2FASECRET
user2@example.com---your_password---YOUR2FASECRET
user3@example.com----your_password----YOUR2FASECRET
user4@example.com|your_password|YOUR2FASECRET
user5@example.com--your_password
```

没有开启 2FA 的账号可省略第三段；以 `#` 开头的行会被自动忽略；重复邮箱会自动更新已有凭据。

4. 点击「开始导入」。首次接入时如果 Cockpit Tools 未开启 WebView2 调试端口，程序会自动以调试参数重启一次 Cockpit Tools，随后逐个完成 OAuth 登录与入库。
5. 如需在授权失效时自动补救：
   - 点击「检测并重导异常」可立即扫描并重导所有授权异常账号；
   - 打开右上角「自动重导」开关，程序会在后台按设定间隔自动巡检并重导（默认 30 分钟，可在「设置」中调整）。

---

## 账号状态说明

| 状态 | 含义 |
| :--- | :--- |
| **待导入** | 已保存到本地加密凭据库，等待执行导入。 |
| **导入中** | 正在隔离浏览器中执行 OAuth 登录与回调提交。 |
| **已导入** | 已成功导入 Cockpit Tools，或 Cockpit 中已存在该账号。 |
| **需重导** | 检测到 Cockpit 授权状态异常或已被撤销，等待重新导入。 |
| **待人工** | 触发人机验证、邮箱一次性验证码或手机短信验证，需人工处理。 |
| **已封禁** | OpenAI 返回账号已停用或已删除，自动跳过不再重试，可点击「清理封禁」一键移除。 |
| **失败** | 密码错误、2FA 密钥无效、网络超时或其他异常，可在「运行日志」查看具体原因。 |

---

## 本地数据与隐私安全

- 本程序完全在本地运行，不连接任何第三方统计或中转服务。
- 账号凭据加密保存在 `%APPDATA%\cockpit-auto-import\vault.enc`，加密方式为 Windows 原生 DPAPI（`CryptProtectData`），仅当前 Windows 登录用户可解密。
- 应用配置保存在 `%APPDATA%\cockpit-auto-import\settings.json`，与程序目录分离，代码仓库与发布包中不包含任何个人配置或账号数据。
- 若需彻底清除本机数据，直接删除 `%APPDATA%\cockpit-auto-import\` 目录即可。

---

## 从源码构建

如需自行修改或编译，需安装以下开发工具：

- **Go 1.24+**
- **Node.js 20+**
- **Wails v2 CLI**：`go install github.com/wailsapp/wails/v2/cmd/wails@latest`

在项目根目录执行：

```bash
cd frontend
npm install
npm run build
cd ..
wails build -s -clean
```

编译产物位于 `build/bin/cockpit-auto-import.exe`。推送 `v*` 格式的 Git Tag 时，GitHub Actions 会自动编译并生成 Windows 发布产物。

---

## License

[MIT](./LICENSE)
