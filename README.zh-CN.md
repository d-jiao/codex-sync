# codex-sync

[English](README.md) | **简体中文**

[![CI](https://github.com/d-jiao/codex-sync/actions/workflows/ci.yml/badge.svg)](https://github.com/d-jiao/codex-sync/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

> 本文是 [英文 README](README.md) 的中文翻译。两者不一致时，以英文版为准。

为 [OpenAI Codex](https://github.com/openai/codex) 的本地数据提供加密的跨设备同步。在一台电脑上开始对话，到另一台上接着聊；配置、规则、技能和记忆也保持一致。

- **存储是你的，密钥也是你的。** 文件在离开本机*之前*就已经过压缩和
  [age](https://github.com/FiloSottile/age) 加密。你的存储桶（Cloudflare R2、S3、GCS、任何兼容
  S3 的服务，或 WebDAV）看不到文件内容。
- **合并，而不是覆盖。** 线程名称和提示词历史会在多台机器之间合并；两边都改过的文件会成为冲突，由你来解决，绝不会被悄悄覆盖。
- **默认谨慎。** 首次 pull 会提供备份选项，被移除的文件会进入回收目录，空的存储桶绝不会清空你的本地文件。

![两台 Mac 把加密后的文件推送到同一个存储桶，再拉取回来；auth.json 和 SQLite 数据库始终留在各自的 Mac 上](docs/images/how-it-works.zh-CN.svg)

codex-sync 仍处于早期阶段（v0.x），支持 macOS 和 Windows：作者每天在两台 Mac 之间使用，Windows 版本在 CI
中测试。欢迎提交 issue 和 pull request。

## 安装

**macOS**（Intel Mac 请把 `arm64` 换成 `amd64`）：

```bash
url=https://github.com/d-jiao/codex-sync/releases/latest/download
curl -fLO $url/codex-sync-darwin-arm64 -fLO $url/checksums.txt
shasum -a 256 --ignore-missing -c checksums.txt
mkdir -p ~/.local/bin
install -m 755 codex-sync-darwin-arm64 ~/.local/bin/codex-sync
```

请确保 `~/.local/bin` 在你的 `PATH` 中。如果是用浏览器下载的，还需要运行
`xattr -d com.apple.quarantine ~/.local/bin/codex-sync`。

**Windows** 10/11，在 PowerShell 中运行（Arm 电脑请把 `amd64` 换成 `arm64`）：

```powershell
$dir = "$env:LOCALAPPDATA\Programs\codex-sync"
$url = "https://github.com/d-jiao/codex-sync/releases/latest/download"
New-Item -ItemType Directory -Force $dir | Out-Null
Invoke-WebRequest "$url/codex-sync-windows-amd64.exe" -OutFile "$dir\codex-sync.exe"
Invoke-WebRequest "$url/checksums.txt" -OutFile "$dir\checksums.txt"
(Get-FileHash "$dir\codex-sync.exe").Hash        # 与下一行的结果比较
Select-String windows-amd64 "$dir\checksums.txt"
[Environment]::SetEnvironmentVariable("Path", [Environment]::GetEnvironmentVariable("Path", "User") + ";$dir", "User")
```

程序没有签名，SmartScreen 可能会要求确认。如果你在 WSL 中使用 Codex，请在 WSL 里安装 Linux 版本。请不要使用低于
0.2.0 的 Windows 版本，它在 pull 时会写出无效的会话文件。

打开新的终端，用 `codex-sync --version` 检查。以后运行 `codex-sync update` 即可原地升级。你也可以[从源码构建](docs/guide.zh-CN.md#从源码构建)。

## 快速开始

**1. 创建存储桶。** 最简单的选择是 Cloudflare R2，免费的 10 GB 对大多数人的对话历史来说绰绰有余。在
[控制台](https://dash.cloudflare.com/)中打开 R2 Object Storage 并创建存储桶，然后在 **Manage R2 API Tokens**
中创建一个权限为 **Object Read & Write** 的令牌。记下 Account ID、Access Key ID 和 Secret Access
Key。其他服务见[存储服务商](docs/guide.zh-CN.md#存储服务商)。

**2. 在第一台机器上：**

```bash
codex-sync init     # 存储、口令、同步范围
codex-sync push
```

**3. 在其他每台机器上**，使用**相同的口令**：

```bash
codex-sync init
codex-sync pull --dry-run     # 可选：预览
codex-sync pull
```

如果这台机器上已有 Codex 文件，pull 会先显示将发生哪些变化，并提供备份选项。口令不会保存在任何地方，没有它就无法恢复你的文件。

**4. 可选：[每天自动同步](docs/guide.zh-CN.md#每天自动同步)**，macOS 使用 launchd，Windows 使用任务计划程序，两者都有安装脚本。

## 两点须知

- **所有机器上的 Codex 版本要保持一致。** 旧版引擎会直接隐藏新版引擎写入的线程，不给任何提示。
- **ChatGPT 桌面应用不会自动发现拉取的线程。** 请退出应用并运行 `codex-sync pull --desktop`，下次启动时线程就会带着名称出现。[原因和具体过程](docs/guide.zh-CN.md#在桌面应用中查看拉取的线程)。

## 日常使用

```bash
codex-sync push               # 上传本地改动
codex-sync pull               # 下载远端改动
codex-sync pull --desktop     # 同上，并让新线程在 ChatGPT 应用中可见（先退出应用）
codex-sync status             # 查看 push 会上传什么
codex-sync diff               # 比较本地与远端
codex-sync conflicts          # 列出并解决冲突
```

- **push 绝不会删除远端文件**，除非加上 `--force`。即使如此，存储桶中仍会保留一份加密副本，可用 `codex-sync trash restore` 恢复。
- **两边都改过时，pull 会保留你的版本**，并把另一个版本存放在它旁边，由 `codex-sync conflicts` 解决。
- **在另一台机器上删除的文件**会移入 `~/.codex-sync/trash/`；如果你在本机改过它，则会留在原处。

使用指南中有[全部命令](docs/guide.zh-CN.md#命令)、[push](docs/guide.zh-CN.md#push) 和
[pull](docs/guide.zh-CN.md#pull) 的具体规则，以及[故障排查](docs/guide.zh-CN.md#故障排查)。

## 同步哪些内容

| 路径（位于 `~/.codex` 或 `$CODEX_HOME` 下） | 范围 | 说明 |
|---|---|---|
| `sessions/`、`archived_sessions/` | sessions | 你的对话 |
| `session_index.jsonl` | sessions | 线程名称，会合并 |
| `history.jsonl` | sessions | 提示词历史，会合并 |
| `attachments/` | sessions | 你添加到线程的附件 |
| `config.toml` | full | 模型服务商、MCP 服务器、项目信任设置 |
| `rules/`、`skills/`、`memories/`、`AGENTS.md` | full | |

范围在 `init` 时选择：`full`（默认）同步上表全部内容，`sessions` 只同步对话相关的行。用 `codex-sync paths`
可以[进一步缩小范围](docs/guide.zh-CN.md#选择同步内容)。

**绝不同步：** `auth.json` 和 `installation_id`（你的登录信息和设备标识）、SQLite 数据库（Codex 会重建它们）、插件、缓存、日志和其他运行时状态。

用户名不同也没问题：主目录路径会在同步时自动转换，[在 macOS 和 Windows 之间](docs/guide.zh-CN.md#在-macos-和-windows-之间同步)也一样。项目文件不会同步，请用
Git。

## 安全

文件在本地用 age（X25519 / ChaCha20-Poly1305）加密，密钥由你的口令经 Argon2id
派生。存储服务商能看到文件名，但看不到内容。存储凭证以明文保存在 `~/.codex-sync/config.yaml` 中，只有你的用户账号可以读取。

细节和威胁模型见 [docs/security.md](docs/security.md) 和
[SECURITY-AUDIT.md](SECURITY-AUDIT.md)（英文）。报告漏洞请见 [SECURITY.md](SECURITY.md)。

## 局限

- 不要在两次同步之间在两台机器上继续同一个线程；那样得到的是需要解决的冲突，而不是合并后的对话记录。
- 项目分组、自动化任务和记忆数据库只存在于 SQLite 中，不会同步。
- Windows 支持刚刚加入。`desktop refresh` 还没有在已安装的 Windows 桌面应用上确认过，欢迎反馈。
- Linux 有发布的程序，也经过测试，但没有定时任务和桌面刷新。
- 还没有 Homebrew 或 npm 包。

## 参与贡献

欢迎报告 bug、提问和提交 pull request。开发流程见 [CONTRIBUTING.md](CONTRIBUTING.md)，架构介绍见
[CLAUDE.md](CLAUDE.md)（均为英文）。

## 许可证

MIT，见 [LICENSE](LICENSE)。codex-sync 是 [claude-sync](https://github.com/tawanorg/claude-sync)
的分支：保留了同步引擎，重写了所有与 Codex 相关的部分，详见 [NOTICE](NOTICE)。
