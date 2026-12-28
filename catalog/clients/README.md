# 客户端关键文件清单

| 渠道 | 游戏版本 | 构建 | 文件数 | 状态 |
|---|---|---|---|---|
| Windows x64 · 独立版 CN | [4.0.25034](./standalone-win64/4.0.25034-cn.json) | cn-25034-65bf62963b34 | 10 | 候选，锁定 package.conf 的 SHA-256 |
| Windows x64 · Steam | [4.0.25034](./steam-win64/4.0.25034-24915780.json) | 24915780 | 9 | 候选，待独立复核 |
| Windows x64 · Steam | [4.0.25725](./steam-win64/4.0.25725-27652027.json) | 27652027 | 9 | 候选，待独立复核 |

Hub 导入时仅核对表中关键文件。游戏根目录存在 steam_api64.dll 时，提示用户删除后重新检查。缺少它不提示，也不会从历史备份或 Steam 下载记录中导入。下文保留原始取样记录。

清单服务于[基底导入](../../docs/product/client-check.md)。收录的单位是渠道、平台、版本、实际构建的组合。普通启动器版和 Steam 版分开。仓库只维护关键文件，字段见 JSON 原件。所有标识符用字符串，避免大整数损失精度。

独立版候选来自本机独立启动器的游戏目录和替换前备份。导入先锁定 package.conf，再校验其中 206 个文件的大小与 SHA-1。升级时按渠道另建参考并复验全量导入、复用和启动。下文 Steam 参考只用于核验及复用资源。

## 第一份参考的来历

2026-12-12，使用本机 Steam App 766570 的安装记录，定位 Depot 766571、清单 8907554352517199288。游戏版本来自 package.conf。当前目录部分文件已被替换，因此不能直接对整目录取样。

- 来自现有根目录：GameAssembly.dll、baselib.dll、steam_api64.dll、package.conf。
- 来自本机替换前备份：rf4_x64.exe、UnityPlayer.dll、启动配置、两个 globalgamemanagers 文件及 lib_burst_generated.dll。
- 逐项核对缓存清单中同相对路径的长度及内容摘要（[字段定义](https://github.com/SteamDatabase/Protobufs/blob/master/steam/content_manifest.proto)，[SteamKit 文件摘要说明](https://github.com/SteamRE/SteamKit/blob/master/SteamKit2/SteamKit2/Types/DepotManifest.cs)），通过后对同一份内容计算 SHA-256。再用 PowerShell 独立复算，10/10 一致，共 126,829,329 字节。以上来自同一台机器，仍计一次取样。
- 本次未把独立 global-metadata.dat 作为必需文件：对应 Steam 清单没有这一项。不同渠道另行确认。公共仓库不存原始下载清单、备份或客户端内容。

## 复核与更新

用另一份来源独立、同渠道同构建的干净本地副本，在仓库根目录使用 Python 3.11+：

~~~powershell
python -B tools/check_client.py "D:\Games\RussianFishing4" --manifest catalog/clients/steam-win64/4.0.25034-24915780.json
~~~

输出按相对路径区分 MATCH、SIZE、HASH、MISSING、REVIEW（附加线索）和 UNREADABLE / CHANGED。退出码 0 表示所列文件吻合且没有命中当前附加规则，1 表示差异或额外线索，2 表示未完成或输入不受支持。工具只读、离线，使用明确传入的参考，默认固定为首份样本，不自动选择版本。

1. 复核者记录渠道、Build、Depot 清单 ID、文件覆盖数、工具版本及差异，相同设备的两份复制品算同一来源。
2. 新构建新增文件，命名为 渠道目录/游戏版本-Build.json，更新上表。沿用相对路径、正整数 bytes 和小写 64 位 sha256；更换关键项需同步修改校验器和规则说明。首次取样为 candidate。
3. 第二位维护者在独立同构建副本上确认一致后，提交复核记录链接，将 review 改为 reviewed。发生差异先排查分发渠道、热修或本地修改；有争议的清单退出推荐，保留历史与原因。不直接用新哈希覆盖历史构建。
4. Hub 随包提供候选或已复核的关键项。候选只用于比对，独立验证通过的本机 Steam 完整清单提供另一条准入路径。

[depot-lock.json](steam-win64/depot-lock.json) 按 Build 与 Depot Manifest ID 记录本机完整清单的 SHA-256、文件数和总大小，保留各构建的历史记录。清单文件本身只在用户本机读取。Hub 先核对清单文件的摘要，再按 Steam 文件记录做完整检查，同时核对关键文件的 SHA-256。新增版本时追加记录，旧构建应继续可复验。
