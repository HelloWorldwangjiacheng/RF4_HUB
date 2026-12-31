# 参与维护

先定位一个玩家场景，描述使用的版本、操作、原结果和预期变化。代码入口见[架构说明](docs/architecture.md)，发版前参考[检查清单](docs/acceptance.md)。

## 开发与检查

Windows x64、[global.json](global.json) 指定的 .NET 10 SDK、PowerShell 7.2+。桌面检查需要可交互的 Windows 桌面和 Edge WebView2。

请安装 global.json 指定的精确版本。SDK 补丁版本会影响打包工具的依赖；升级 SDK 时请一并更新锁文件，并在 Windows 上验证还原和打包。

~~~powershell
./scripts/prepare-samples.ps1      # 构建四个随附示例并验证源码锁，发布脚本自动执行
./scripts/check.ps1                 # 锁定还原、编译、合成数据回归
./scripts/check.ps1 -Desktop        # 加上独立空库桌面检查
dotnet run --project app -- --workspace "D:\Hub Dev\My Library"
./scripts/build.ps1 -SelfTest       # 生成程序、ZIP、SHA-256 并复验发布版
node --test tests/Preview.cjs        # 模拟发布、替换和失败保护（Node.js 24）
./scripts/package-theme-kit.ps1     # 从新暂存目录生成主题开发包和 SHA-256
~~~

首次运行时选择空目录。测试目录和分发包写在 artifacts/ 与 dist/。发布脚本从新建的暂存目录取文件，本机 workspace.txt 仅用于定位本地测试资料库。PR 只做检查和打包。合并到 main 后，Windows 检查通过的包会自动发布为[滚动预览版](docs/acceptance.md#滚动预览版)。正式版仍由维护者核对后手动发布。

### 启动器面板和桌面自检

PR、推送到 main 和手动运行 Windows checks 都会在 GitHub 托管的 Windows 环境执行这两项检查。`offline` 要求 `panel`、`tests` 和 `package` 全部成功，任一失败、取消或跳过都会阻止预览发布。

面板检查使用 Node.js 24。在仓库根目录打开 PowerShell，进入 `compatibility` 安装锁定的 Playwright 和配套的无头 Chromium。测试串行执行，避免多个浏览器争用 CPU 导致超时。

~~~powershell
Push-Location compatibility
try {
    npm ci --ignore-scripts
    if ($LASTEXITCODE) { throw '安装面板依赖失败' }
    node node_modules/playwright/cli.js install chromium --only-shell
    if ($LASTEXITCODE) { throw '安装 Chromium 失败' }
    $files = @(Get-ChildItem -LiteralPath cmd/launcher -File -Filter '*_test.cjs' -Force)
    if (!$files.Count) { throw '未找到面板测试' }
    node --test --test-concurrency=1 $files.FullName
    if ($LASTEXITCODE) { throw '面板测试失败' }
} finally { Pop-Location }
~~~

安装依赖后也可在 `compatibility` 运行 `make ui-test`。如需复用本机 Chromium 或 Edge，可将 `RF4_TEST_BROWSER` 设为其可执行文件路径，省去浏览器下载。使用配套 Chromium 前请清除此变量。

`./scripts/check.ps1 -Desktop` 已包含还原、编译和离线回归。CI 会检查 WebView2 运行时，缺失时验证微软安装程序签名、静默安装并复查。自检复用已构建的 Go 辅助程序。桌面程序使用独立的 `artifacts/qa/desktop-<GUID>` 空库，必须在 180 秒内以 0 退出，且本轮 `reports/ui/success.txt` 有内容、无 `failed.txt`。

桌面自检失败时，可在本机查看该空库中的 `reports/ui`。CI 仅上传运行器临时目录下本轮新建的 `desktop-check.txt`，保留 3 天。摘要包含失败状态、截图数量和可提取的源码行号。请勿上传资料库、截图或原始错误日志。

### 会话命令回归

`./scripts/check.ps1` 会运行[会话路由检查](tests/SessionRoutes.cs)。测试从编译时嵌入的 `core/HubSession*.cs` 读取 `switch (action)` 的字符串分支。每条命令和三个未知操作都用同一组参数在临时空库中运行两次，一次正常执行，一次在调用前取消。许多命令预期会拒绝请求，成功流程另有场景测试。

[结果快照](tests/SessionOutcomes.txt) 的各行按命令标识匹配，顺序不限。用 ` | ` 分隔命令标识、调用签名、正常结果和可选的预取消结果。前两列分别取命令名和调用表达式的 UTF-8 SHA-256 前 16 位十六进制字符。调用签名包含转发参数和会话辅助方法中的调用，忽略空白与注释。即使两条命令在空库里返回相同异常，交换调用目标仍会触发检查。

修改路由后，先对照报错中的命令名、标识和调用表达式核实变更及副作用，再更新对应行。调用内的变量改名也可能改变签名。行为基线来自 `9af1f53`。收藏重置使用临时文件验证删除，恢复连接在游戏或登录进程运行时会提前拒绝。测试临时切换应用目录，须与同进程内其他测试串行运行。

## 可选集成检查

使用专用测试库，运行前退出这份库的桌面窗口。下列命令按需使用。示例中的路径应替换为本机位置。

~~~powershell
$library = 'D:\Hub QA\library'
dotnet run --project tests -- download
dotnet run --project tests -- verify $library
dotnet run --project tests -- space $library
dotnet run --project tests -- first-play-check 'D:\Hub QA\hub-check-solo' 'D:\RF4\Game' 'D:\Hub QA\server.zip'
dotnet run --project tests -- replica $library
dotnet run --project tests -- ui $library artifacts/dotnet/bin/RF4Hub/debug_win-x64/RF4Hub.exe
dotnet run --project tests -- bench $library dist/RF4-Hub/RF4Hub.exe
~~~

- download 在临时目录真实下载社区发布包，取消一次后重试。verify 读取全部受管文件并更新检查记录，space 按物理文件标识统计。
- first-play-check 使用全新的同盘 NTFS 测试库、可链接的游戏目录和受信清单中的原始服务 ZIP。只验证离线准备、建档和重试，不调用登录器或启动服务。保留测试库供检查。
- replica、ui、bench 对应单独的本机联调。它们在同卷建临时资料库，按已锁定的组件重新创建环境，结束后清理。需要支持受保护硬链接的 NTFS 和足够磁盘空间。replica 使用真实社区程序、临时端口和新建的测试存档。ui 使用调试版，通过界面执行变更和撤销。bench 使用发布版，补齐十套环境并连续启动五次。
- 按上游锁准备增强模拟器工作目录、双端 Remote Shop 测试环境后，可执行 `./scripts/check-overlay.ps1 -Simulator <增强工作目录> -World <双端环境目录> -Go <go.exe>`。测试通过 Go overlay 加载，数据库和身份在测试内创建。

### 更新增强版源码基线

在 [OfcmBaseline.props](integrations/OfcmBaseline.props) 一并填写 OFCM 提交、源码归档 SHA-256、该提交的 `server/overlay/upstream.lock.json` 中的模拟器提交及客户端 `OfcmApi.CurrentVersion`。把这两个提交的 `server/overlay/compatibility.json` 和 `internal/buildinfo/host.json` 分别存入[源码契约快照](integrations/OfcmBaseline.contracts.json)的 `ofcm` 和 `rf4ss`。执行 `./scripts/prepare-samples.ps1 -Archive <源码归档>` 复验源码、接口和四个内嵌示例。构建服务端时还会检查实际的 Host 契约。预编译发行版独立解析自己的兼容清单，跟进一般修复不需要更新此基线。

### 复验客户端增强构建

在独立测试目录内，分别用完整运行库 ZIP 和同一游戏版本的互操作目录验证。测试库目录名须以 `hub-check-` 开头；第二条命令会查询上游版本。每条命令都验证重复构建能否复用本地结果。

~~~powershell
$pin = ([xml](Get-Content -Raw integrations/OfcmBaseline.props)).Project.PropertyGroup.OfcmCommit
dotnet run --project tests -- build-client-check 'D:\Hub QA\hub-check-zip' 'D:\Hub QA\client.zip' $pin
dotnet run --project tests -- build-client-check 'D:\Hub QA\hub-check-interop' 'D:\Hub QA\BepInEx\interop' latest
~~~

## 界面与翻译

界面文字通过 `tr` 读取，[词表](frontend/translations.js) 以中文原文为键。同步更新英文、法文和俄文，保留变量和用户输入；检查[宽窄窗口及插画](docs/design/README.md)。

在仓库根目录执行 `npm --prefix tests ci --ignore-scripts` 安装检查依赖，再运行 `node --test tests/Translations.cjs`。检查会在词表求值前查重，核对全表三语译文，并用实际的 `tr` 验证中文回退和译文。

检查按 `frontend/index.html` 引用的脚本扫描 `tr` 的中文字符串、无插值模板及三元表达式的固定分支，也会递归检查 `labels` 数组和对象中的固定文案。查键前按 `trim()` 去掉首尾空白。变量、拼接、插值、其他间接调用、后端消息和独立主题仍需按场景验证。

主界面行为测试使用 `node:test`，放在 `tests/` 顶层，文件名以 `.cjs` 结尾。Windows checks 自动发现这些文件。翻译、自由主题和发布测试保留各自的独立步骤。测试辅助文件请放到子目录。

内置主题共用页面和操作。请在功能模块中改一次，再切换浅色与深色检查。新增配色从 [appearance.json](catalog/appearance.json) 进入，不必复制页面。自由主题参考 [API 4](docs/free-themes.md)。修改主题接口时用 Node.js 22+ 运行：

```powershell
node tests/FreeThemes.cjs
node scripts/build-theme-kit.cjs
```

打开 `artifacts/theme-kit/RF4-Free-Preview.html`，用最小示例和一套完整作品检查。桌面端再运行 `./scripts/check.ps1 -Desktop`，验证实际隔离、导入与恢复。

## 评审材料

| 改动 | 提供的证据 |
| --- | --- |
| 客户端构建或校验策略 | [关键清单与复核记录](catalog/clients/README.md)、渠道和构建、本地工具输出、独立来源范围 |
| 体验、交互和插图 | [设计规范](docs/design/README.md)、真实的宽窄窗口预览、失败和返回路径；附示例数据截图 |
| 社区组件 | 固定上游来源、支持版本、原版和增强版的独立验收、回退方法 |
| 资料库或存档 | 旧索引兼容性、空间不足、文件占用、中断恢复、进度保留 |

保持 [README](README.md) 和[玩家指南](docs/guide.md)的链接可用。素材提交实际使用的本地 SVG 或压缩 WebP；需要重新渲染封面时，用装有 playwright-core 与 Chrome 的 Node 环境运行 `node scripts/render-covers.cjs`。截图只留关键场景。仓库中使用示例路径，避免附带真实游戏、存档、账号、证书和原始日志。

随附示例在 scripts/prepare-samples.ps1 固定社区源码提交与 SHA-256。首次构建需获取源码与 NuGet 依赖；可用 -Archive 指定同一摘要的本地源包。升级时同步检查 core/Hub.Core.csproj、scripts/build.ps1、integrations/ModCatalog.cs 的版本与资源名称，更新 notices 来源说明和名录。用 samples-check 配合专用 Provision 测试环境验证双端部署与还原，再执行带 -SelfTest 的发布构建。
