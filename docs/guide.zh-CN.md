# codex-sync 使用指南

[English](guide.md) | **简体中文**

> 本文是[英文指南](guide.md)的中文翻译。两者不一致时，以英文版为准。

[README](../README.zh-CN.md) 之外的细节：存储选项、定时同步，以及每个命令究竟会对你的文件做什么。

- **设置：** [存储服务商](#存储服务商) · [init 向导](#init-向导) · [从源码构建](#从源码构建) ·
  [每天自动同步](#每天自动同步) · [macOS 与 Windows](#在-macos-和-windows-之间同步)
- **使用：** [命令](#命令) · [选择同步内容](#选择同步内容) ·
  [桌面应用](#在桌面应用中查看拉取的线程) · [故障排查](#故障排查)
- **文件会发生什么：** [push](#push) · [撤销强制 push](#撤销强制-push) · [pull](#pull) ·
  [冲突](#冲突) · [首次拉取](#首次拉取到已有文件的机器)

## 存储服务商

| 服务商 | 免费额度 | 适合 |
|---|---|---|
| **Cloudflare R2**（推荐） | 10 GB 存储，每月 100 万次写入、1000 万次读取，无出站流量费 | 个人使用 |
| **AWS S3** | 前 12 个月 5 GB，之后约 $0.023/GB | AWS 用户 |
| **Google Cloud Storage** | 5 GB，每月 5 千次写入、5 万次读取 | GCP 用户 |
| **兼容 S3 的服务** | 各不相同 | Backblaze B2、MinIO、Wasabi、DigitalOcean Spaces、自建服务 |
| **WebDAV** | 你自己的服务器 | Nextcloud / ownCloud 用户 |

所需空间取决于你的对话历史：`sessions/` 和 `archived_sessions/` 从几 MB
到几百 MB（长期使用的情况）不等，上面每一档免费额度都够用。

Cloudflare R2 的步骤见 [README](../README.zh-CN.md#快速开始)。其他服务商：

<details>
<summary><b>AWS S3</b></summary>

1. [S3 Console](https://s3.console.aws.amazon.com/s3/bucket/create) → Create bucket
2. [IAM Security Credentials](https://console.aws.amazon.com/iam/home#/security_credentials) → Create access keys

你需要：Access Key ID、Secret Access Key、Region。
</details>

<details>
<summary><b>Google Cloud Storage</b></summary>

1. [Cloud Storage](https://console.cloud.google.com/storage/create-bucket) → Create bucket
2. [Service Accounts](https://console.cloud.google.com/iam-admin/serviceaccounts) → 创建服务账号，授予 **Storage Object Admin** 角色 → Create JSON key

你需要：Project ID 和服务账号的 JSON 文件（或者运行 `gcloud auth application-default login`）。
</details>

<details>
<summary><b>兼容 S3 的服务</b>（Backblaze B2、MinIO、Wasabi、DigitalOcean Spaces 等）</summary>

任何提供 S3 兼容 API 的服务商都可以通过 **S3-compatible (custom endpoint)**
选项使用。先在服务商那里创建存储桶和应用密钥，再传入它的 S3 端点 URL：

```bash
codex-sync init --provider s3-compatible --endpoint https://s3.us-west-004.backblazeb2.com
```

你需要：Endpoint URL、Access Key ID、Secret Access Key、Bucket。签名区域会从端点自动识别（例如
`us-west-004`）；不使用区域的服务商会得到 `auto`。

如果服务器不能把存储桶解析为子域名（Ceph RGW、没有泛域名 DNS 的 MinIO），请加上 `--use-path-style`，用
`endpoint/bucket/key` 代替 `bucket.endpoint/key` 来访问对象：

```bash
codex-sync init --provider s3-compatible --endpoint https://ceph.example.com --use-path-style
```

此选项默认关闭，Backblaze B2、Wasabi 和 DigitalOcean Spaces 都不需要。使用自定义端点时，还会放宽 AWS SDK
默认的完整性校验头，因为有些服务商会拒绝它们；AWS S3 本身不受影响。
</details>

<details>
<summary><b>WebDAV</b>（Nextcloud、ownCloud 等）</summary>

无需创建存储桶，直接指向你现有的服务器即可。

1. Nextcloud：Settings → Security → Devices & sessions → **Create app password**
2. 记下你的 WebDAV URL：`https://your-server/remote.php/dav/files/USERNAME/`

你需要：WebDAV URL、用户名、应用密码。向导会为你创建 `codex-sync` 子目录。

对象名称按路径的每一段分别做百分号编码，因此名称中含有空格、`#`、`?` 或 `%` 的附件也能正常上传、列出和下载。
</details>

## init 向导

向导会依次引导你完成：

1. **存储服务商**及其凭证（也都可以通过命令行参数传入，见 `codex-sync init --help`）。
2. **加密密钥。** *口令*（推荐，至少 12 个字符）：相同的口令在每台机器上生成相同的密钥，不需要复制任何东西。
   *随机密钥*：不用记口令，但你必须自己把 `~/.codex-sync/age-key.txt` 复制到每台机器。
3. **连接测试**，检查能否访问存储桶。
4. **同步范围**：`full`（[同步哪些内容](../README.zh-CN.md#同步哪些内容)表格中的全部内容）或 `sessions`（仅对话）。用 `--scope full` 或 `--scope sessions` 可以跳过这个问题。

## 从源码构建

需要 [Go](https://go.dev/dl/) 1.24 或更高版本。

```bash
git clone https://github.com/d-jiao/codex-sync
cd codex-sync
make build && make install    # 安装到 ~/.local/bin/codex-sync（可用 INSTALL_DIR=... 修改）
codex-sync --version
```

## 每天自动同步

**macOS（launchd）：**

```bash
curl -fsSLO https://raw.githubusercontent.com/d-jiao/codex-sync/main/scripts/launchd/install-agent.sh
sh install-agent.sh               # 安装并立即运行一次
sh install-agent.sh --uninstall   # 移除
```

如果你有源码，`make install-launchd` 会先编译并安装程序，再运行同一个脚本；`make uninstall-launchd` 移除定时任务。

这会注册一个当前用户的 launchd 任务（`~/Library/LaunchAgents/com.codex-sync.daily.plist`），立即运行一次
`codex-sync pull -q && codex-sync push -q`，之后每天 03:00（可用 `--at HH:MM` 修改）和每次登录时运行。输出写入
`~/Library/Logs/codex-sync.log`；如果有文件失败，任务会以非零状态退出，日志会说明是哪个文件、为什么失败。

定时任务从不使用 `push --force`：无人值守的运行不应该删除远端文件。而且它会先 pull，把你在本地删除的文件恢复回来，所以要在每台机器上都删除某个文件，需要你主动运行
`codex-sync push --force`。

launchd 任务读不到你的 shell 环境变量。如果你使用自定义的 Codex 目录，请运行
`CODEX_HOME=/path/to/home sh install-agent.sh`，这个值会在安装时写入任务（要修改就重新运行一次）。CLI
本身没有内置定时功能。

**Windows（任务计划程序）：** 下载 [`install-task.ps1`](../scripts/windows/install-task.ps1)，然后在 PowerShell 中运行：

```powershell
powershell -ExecutionPolicy Bypass -File install-task.ps1              # 安装并立即运行一次
powershell -ExecutionPolicy Bypass -File install-task.ps1 -Uninstall   # 移除
```

它会为当前用户注册一个任务，不需要管理员权限：每天 03:00 先 pull 再 push，错过的运行会在你登录后尽快补上。日志在
`%USERPROFILE%\.codex-sync\sync.log`。如果设置了 `CODEX_HOME`，安装时会写入任务。任务启动时可能会短暂闪过一个
PowerShell 窗口。

## 在 macOS 和 Windows 之间同步

对话可以双向同步。Mac 上 `/Users/you/code/app` 中的项目，在 PC 上对应 `C:\Users\you\code\app`。如果项目放在别处，
请在两台机器的 `~/.codex-sync/config.yaml` 中给该位置取相同的名字：

```yaml
path_map:
  'D:\work': WORK      # 在 PC 上；在 Mac 上写 ~/work: WORK
```

- 只会转换路径，不会同步项目文件本身；项目文件请用 Git。
- 正文和命令输出中的路径，在 Windows 上会使用正斜杠（`C:/Users/you/...`），这同样有效；工作目录使用反斜杠。
- `config.toml` 中常有只适用于某个系统的命令和沙箱设置。混用两种系统时，请选择 `--scope sessions`，或运行
  `codex-sync paths remove config.toml`。
- Windows 不允许的文件名（`a:b`、`NUL`、以点结尾）会在 Windows 上报错，而不会以别的名字保存。

## 命令

| 命令 | 作用 |
|---|---|
| `init` | 设置存储、密钥和同步范围（交互式向导） |
| `push` | 上传本地改动；列出本地已删除的文件（`--force` 会在远端也删除它们） |
| `pull` | 下载远端改动；按[下文](#pull)所述合并、标记冲突或移入回收目录 |
| `desktop refresh` | 让拉取的线程在 ChatGPT 桌面应用中可见 |
| `status` | 显示待上传的本地改动 |
| `diff` | 显示本地与远端的差异 |
| `conflicts` | 列出并解决 `.conflict.*` 冲突副本 |
| `paths` | 管理同步路径和排除规则 |
| `trash` | 列出（`trash list`）或恢复（`trash restore <batch>`）强制 push 所删文件的远端副本 |
| `reset` | 删除本地配置、密钥和同步状态（保留 `trash/`） |
| `update` | 更新到最新发布版（校验 `checksums.txt`） |
| `changelog` | 显示发布历史 |

每个命令都支持 `-q` / `--quiet`，方便在脚本中使用。错误仍会输出到 stderr，只要有文件失败，push 或 pull
就会以非零状态退出，因此 `pull -q && push -q` 会在遇到第一个问题时停下。

### 常用参数

```bash
codex-sync pull --dry-run         # 预览下载、合并、冲突和移除
codex-sync pull --force           # 跳过首次拉取的确认提示
codex-sync pull --no-delete       # 绝不把本地文件移入回收目录
codex-sync pull --desktop         # 成功拉取后刷新桌面应用

codex-sync push --force           # 同时删除本地已删文件的远端副本

codex-sync init --passphrase      # 只重新输入口令（保留存储配置）
codex-sync init --force           # 从头开始：覆盖配置和密钥
codex-sync init --scope sessions  # 仅同步对话

codex-sync reset                  # 删除 config.yaml、age-key.txt、state.json
codex-sync reset --remote         # 同上，并删除存储桶中的所有对象
```

`reset` 从不触碰 `~/.codex`，也从不触碰 `~/.codex-sync/trash/`，所以之前 pull 移除的文件仍可找回。之后运行
`codex-sync init` 即可重新设置。

## 选择同步内容

```bash
codex-sync paths                    # 列出同步路径和排除规则
codex-sync paths add <path>         # 添加 ~/.codex 下的路径
codex-sync paths remove <path>      # 停止同步某个路径
codex-sync paths exclude <glob>     # 在同步目录中跳过匹配 glob 的文件
codex-sync paths unexclude <glob>   # 移除一条 glob 规则
codex-sync paths reset              # 恢复默认设置
```

排除规则是 glob，按相对于 `~/.codex` 的路径匹配，也可以直接在 `~/.codex-sync/config.yaml` 中编辑：

```yaml
exclude:
  - "*.tmp"
  - "attachments/**"
  - "skills/**/node_modules/**"
```

`init` 时选择的范围是上限：在 `sessions` 范围下，`paths add` 会拒绝对话相关内容之外的路径，而不是悄悄扩大范围。

## Push

上传自上次同步以来内容有变化的文件。如果某个文件还有未处理的 `.conflict.*` 冲突副本，它会被跳过并报错，直到你用
`codex-sync conflicts` 解决为止；冲突副本本身从不上传。

**默认情况下，本地删除的文件不会在远端删除。** 否则，过期的检出、恢复的备份或没配好的 `sync_paths`
都可能删掉其他机器要拉取的副本。push 只会把它们列出来：

```
2 file(s) deleted locally are still in storage:
  • sessions/rollout-2026-09-12.jsonl
  • memories/old-note.md
  Run codex-sync push --force to delete them remotely too.
```

`push --force` 会删除它们，但如果某个对象在你上次同步之后被另一台机器替换过，它仍会拒绝删除：该文件会作为冲突报告，并保留在存储中。请先
pull，再重新 push。每次删除前都会再检查一遍。删除时每次并行处理十个文件。

**会话被压缩不算改动。** 会话闲置一周后，Codex 会把它压缩（`.jsonl` 变成
`.jsonl.zst`），继续该会话时再解压。codex-sync 把两者视为同一个会话，存储桶里始终保存纯文本，因此两种形式都会转换路径。0.2.0
及更早版本会把压缩文件当作另一个文件上传：请升级每台机器并 push 一次，之后 `push --force` 会清理这些残留。

完全不提供版本信息的存储（有些 WebDAV 服务器不返回 ETag）只能靠时间戳保护，这类删除会单独列出：

```
1 file(s) were deleted remotely without a version check:
  • memories/old-note.md
  Your storage reports no version for these objects, so a copy another
  device uploaded in the last moments may have been removed with them.
```

### 撤销强制 push

这些检查无法排除与其他设备的所有竞争情况。因此，强制 push 删除的每个对象都会先复制到同一存储桶的
`_trash/<batch>/` 下，并保持加密。如果副本写入失败，就不会执行删除：

```
✓ Copies of the 2 deleted file(s) are in _trash/20260920-141500Z/ on the remote.
  They stay until you remove them or a bucket lifecycle rule expires them.
```

这些副本不属于同步内容：pull 从不下载它们；只剩这些副本的存储桶仍视为空，因此不会导致本地文件被删除。要撤销删除：

```bash
codex-sync trash list                        # 列出各批次及其文件数和大小
codex-sync trash restore 20260920-141500Z    # 复制回原来的键
codex-sync pull                              # 再把文件拉取下来
```

恢复时会跳过其他设备此后重新创建的文件（以较新的版本为准），并报告哪些文件没有动。远端回收站不会自动清理；你可以自己删除旧批次，也可以给
`_trash/` 前缀设置生命周期规则（R2、S3 和 GCS 都支持按时间过期），让副本在例如 30 天后过期。`reset --remote`
会把它们连同其他所有内容一起删除。

## Pull

![pull 对每个文件的处理：下载、冲突、合并、移入回收目录，或保留并提示](images/pull-decisions.zh-CN.svg)

- **下载远端新增和有改动的文件。**
- **两边都改过 → 冲突。** 保留本地文件，远端副本存放在它旁边，名为
  `<file>.conflict.<timestamp>`。冲突副本只存在于本地：从不上传、不跟踪，也不会被之后的 pull 移除。
- **`session_index.jsonl` 和 `history.jsonl` 会合并**，不会产生冲突：远端和本地的内容取并集（前者按线程
  id，以最新的 `updated_at` 为准；后者按不重复的行，以 `ts` 排序），写回本地，并在下次 push
  时上传合并结果。两台机器最终会逐字节一致。
- **远端已消失的文件**（在另一台机器上被删除或归档）会移入
  `~/.codex-sync/trash/<timestamp>/`，但仅限于自上次同步以来本地没有改动的文件。本地改过的文件会留在原处并提示你。`--no-delete`
  可关闭此行为，`--dry-run` 可预览。没有任何东西会引用回收目录，旧批次可以放心删除。
- **有改动的会话以纯文本 `.jsonl` 写入，**并替换本地原有的压缩文件。Codex 之后会自行重新压缩。
- **空的远端绝不会导致任何文件被移除。**
- **pull 的写入是原子的，且只写在 `~/.codex` 内。** 每个文件先写入临时文件，再重命名到目标位置，因此 pull
  中断后，留下的要么是旧文件，要么是新文件。经过符号链接的路径会被拒绝并报告，不会跟随写入。这与 push
  一致：push 会跳过符号链接，而不是上传它指向的内容。

## 冲突

```bash
codex-sync conflicts                # 交互式
codex-sync conflicts --list         # 只列出
codex-sync conflicts --keep local   # 全部保留本地版本
codex-sync conflicts --keep remote  # 全部保留远端版本
```

交互模式的按键：**l** 保留本地，**r** 保留远端，**d** 查看差异，**s** 跳过，**q**
退出。解决冲突后，冲突副本会被删除；下次 push 会上传你保留的版本。

## 首次拉取到已有文件的机器

当 `~/.codex` 中已有内容时，pull 会：

1. 显示哪些文件将被覆盖、保留、合并或下载；
2. 询问你要**备份**、**覆盖**还是**中止**；
3. 选择*备份*时，先把现有文件复制到 `~/.codex.backup.<timestamp>`。备份包含的文件与 push
   会上传的文件相同，所以 `auth.json`、SQLite 数据库和你排除的内容都不在其中。

`pull --dry-run` 只显示预览，不做任何改动；`pull --force` 跳过提示（用于脚本）。

## 在桌面应用中查看拉取的线程

**为什么需要这一步。** ChatGPT 桌面应用维护着自己的线程目录。首次完整构建之后，它只查看比上次所见更新的线程，而同步过来的线程时间戳更早，所以不会自动出现在侧边栏。Codex
本身也不会重新读取同步过来的索引，因此拉取的线程在 CLI 中也没有名称。

**怎么做。** 退出 ChatGPT 应用，然后任选其一：

```bash
codex-sync pull --desktop      # 拉取，然后刷新
codex-sync desktop refresh     # 之前已拉取过，只刷新
```

重新打开应用，拉取的线程就会带着名称出现。

**刷新时依次执行：**

1. 把 Codex 数据库和 `session_index.jsonl` 备份到 `~/.codex-sync/db-backup-<timestamp>/`（`--no-backup` 可跳过）。
2. 运行一次应用自带的引擎，为磁盘上的所有 rollout 建立索引。报告会列出所用的引擎。
3. 对没有名称的线程，把同步来的 `session_index.jsonl` 中的名称写入引擎数据库（`--no-names` 可跳过）。
4. 安排应用在下次启动时完整扫描一遍目录。
5. 把线程放进应用中与其启动文件夹对应的项目（`--no-projects` 可跳过）。

**注意事项：**

- 只要 ChatGPT 应用或任何 `codex` 进程还在运行，它就会拒绝执行，因为它们占用着数据库。遇到这种情况，`pull --desktop`
  仍会完成拉取，然后提示应用正在运行，并以非零状态退出，因此 `pull --desktop && push` 会停在这里；请退出应用，再运行
  `codex-sync desktop refresh`。
- 可以放心地重复运行。
- 项目不会同步：请先在每台机器的应用中把文件夹添加为项目，再运行刷新。如果线程早于项目存在，应用会把它们留在项目之外，第 5 步就是用来纠正这一点的。
- 你从项目中移出的线程，以后刷新时不会被放回去。但第一次刷新无法区分是你移出的还是应用标记的，因此可能会放回你之前移出的线程。已归档的线程也包括在内。
- 如果拉取的线程仍未出现，请关闭应用与另一台机器的远程连接。两者同时启用时，应用会把每个线程列出两次，本地副本可能不会显示。
- 与 ChatGPT 账户中的项目关联的项目不只是一个文件夹：在应用中移除它，可能会删除在线项目及其中的聊天。
- 在 Windows 上，应用的引擎位于 `%LOCALAPPDATA%\OpenAI\Codex\bin`，由应用在首次启动时放入。如果应用设置为在 WSL
  中运行智能体，线程会保存在 WSL 里，这个命令无法处理。
- 使用的是 ChatGPT 应用自带的引擎；可用 `--codex-bin` 或 `$CODEX_BIN` 指定其他引擎。不同版本的引擎可能会迁移所有
  Codex 数据库，所以会把它们全部备份（引擎的日志库除外）。
- 备份会不断累积：每次运行都会写入一份完整副本，历史较多时远超 100 MB。没有任何东西会引用它们，旧的
  `db-backup-*` 目录可以放心删除。

## 故障排查

**在新机器上输错了口令。** `init` 会用存储桶验证口令，并让你重试；之后也可以只重新输入口令，不必重新设置存储：

```bash
codex-sync init --passphrase
```

**忘记了口令。** 口令不会保存在任何地方，没有它就无法恢复加密的文件。只能重新开始：

```bash
codex-sync reset --remote   # 删除远端文件和本地的配置、密钥、状态（保留 trash/）
codex-sync init             # 用新口令重新设置
codex-sync push             # 从这台机器重新上传
```

**在两台 Mac 上都继续过的线程变成了冲突。** 这是预期行为：两台机器在两次同步之间都向同一个 rollout
文件追加了内容。用 `codex-sync conflicts` 选择一边；另一份对话记录在冲突副本中。请避免在两次同步之间在两台机器上继续同一个线程。

**桌面应用中看不到拉取的线程。** 见[在桌面应用中查看拉取的线程](#在桌面应用中查看拉取的线程)。如果 `desktop refresh`
提示应用正在运行，请退出它（以及所有 `codex` 进程）后重试。

**定时任务不再同步。** 查看 `~/Library/Logs/codex-sync.log`（macOS）或
`%USERPROFILE%\.codex-sync\sync.log`（Windows），最后几行会写明哪个文件失败以及原因。只要有未解决的冲突，push
就会一直失败，直到你运行 `codex-sync conflicts`。

**找回被 pull 移除的文件。** 到 `~/.codex-sync/trash/<timestamp>/` 中查找；文件保留了原来的相对路径。
