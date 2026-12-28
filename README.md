# OmniForge

OmniForge 是面向 Windows 11（x64）的安卓固件拆解、编辑、可视化移植、AVB 签名与打包桌面工作台（Go + Wails v2 + TypeScript），采用深色 MD3 IDE 式工作区布局，提供纯离线本地固件处理与排错能力。

## 快速开始

1. 到 [Releases](https://github.com/asny374/OmniForge/releases) 下载 `OmniForge-v*-win-x64.zip` 并解压，可用附带的 `SHA256SUMS.txt` 核对压缩包哈希。
2. 保持 `plugins\` 目录与 `OmniForge.exe` 同级，直接运行 `OmniForge.exe`。程序运行时会在同级目录生成 `OmniForge_Data\` 保存设置、日志、工程状态与移植看板。
3. 基本流程：导入整包或单分区镜像 → 解包与编辑 / 移植编排 → 运行刷前防卡米预检与 AVB 签名 → 将成品导出到新目录。
4. 窗口关闭默认支持最小化到系统托盘在后台继续运行长任务；可在「设置」中调整关闭行为。
5. 修改和刷机前请保留原始固件包备份。

## 工作区布局与桌面体验

- **IDE 式四区布局**：左栏为项目/分区树（供体包、底包、分区工作树、Boot / Vendor_Boot、线刷包工程与外部文件，支持右键快捷操作与工作区存储清理），中区为多标签工作区与子工具切换栏，右栏为随上下文联动的属性检查器，底栏为可折叠的全局运行日志控制台。
- **高效率交互**：支持拖拽调节左右栏宽度、窄屏与 150% DPI 自适应、全局功能与模块搜索（`Ctrl+K`）、窗口拖放固件/镜像/目录智能推荐下一步操作、最近打开文件历史与一键归档工作树释放磁盘空间。
- **后台托管**：支持最小化到 Windows 系统托盘继续执行解包、回打包与移植任务，任务完成或失败时给出通知提示，避免误关打断耗时任务。

## 功能

- **整包、OTA 与双包深度对比**：
  - 小米线刷包（TGZ / ZIP）预览、按需提取与回打包。
  - `payload.bin` 体检、分区提取、结构生成、远程 URL 单分区直提（HTTP Range）以及 Markdown 分区 SHA-256 与增量预检清单导出。
  - `sdat` / `.dat.br` 双向转换。
  - 双包深度差异对比（支持压缩包与已解包目录、文件与 Prop 逐行差异），支持勾选条目一键导出无损 Magisk / KernelSU / APatch 补丁模块 ZIP，或直接转为移植看板的文件补丁与 Prop 合并规则。
- **分区、Super、Boot 与硬件体检**：
  - `ext4` / `EROFS` 分区镜像的浏览、编辑与原格式/自定义回打包，`F2FS` 只读体检与提取。
  - 已解包工作树「外部改动体检」：对照 `fsctx` 基线自动识别资源管理器手动增删文件及缺失的 SELinux 上下文。
  - `super` 动态分区拆解、替换重组与回打包成品放入 `super.img` 的空间预演（含分组上限与增减差值计算）。
  - 跨文件系统转换（`ext4 ↔ EROFS`）一键联动扫描并修补 `fstab`。
  - `boot` / `vendor_boot` 拆包回打包与 `.ko` 内核驱动 ELF `.modinfo`（`vermagic`）跨代 GKI 兼容性体检。
  - `dtbo.img` 只读头部与设备树叠加表体检、镜像分段扫描与 `sparse` 转换。
- **改包、精简、语义与安全清理**：
  - `prop` 联动编辑、修订历史回退与一键安全组合预设（高刷提示、降日志噪、30 级音量、Camera HAL3 等）。
  - 预装应用精简（内置 UAD-ng 百科、删前反向依赖风险检查、无损模块导出与「纯瘦身并原格式回打包」一条龙）。
  - 通用无损模块 ZIP 导出（支持打包前目录树预览与嵌套路径校验）。
  - 离线 Root 注入（Magisk / KernelSU / APatch）。
  - 强开 ADB 调试预设（含 ColorOS / HyperOS 等模板）与发布前安全体检/一键清理调试与 `permissive` 标志。
  - 语义资源套件（开机动画、字体、GApps 体检、GIF / PNG 序列一键生成零压缩 `STORE` 开机动画 ZIP）。
  - 修改配方捕获、兼容性体检与多目标批量重放。
- **AVB 签名与刷前防卡米预检**：
  - 「刷前防卡米红黄绿灯总预检」：汇总检测 `ext4 shared_blocks`、EROFS 压缩算法内核兼容性、Super 空间预算、`fstab` 格式匹配与调试标志残留。
  - AVB 离线重签、DPAPI 加密密钥库、信任锚核对、分区大小上限守卫，以及 `vbmeta` 多分区批量链式重签队列。
- **可视化移植看板**：
  - 四列自由编排（输入 / 决策 / 修改 / 输出）、四套内置初始模板、分区取舍与实时 `super` 空间估算、Prop 冲突双栏合并与 XML 特性开关对齐。
  - 纯 Go `debug/elf` 动态库（`.so`）缺失 `DT_NEEDED` 依赖体检（区分 `arm64`/`arm` 架构并标注供体包命中情况）。
  - 支持卡片「执行前暂停确认（断点）」、实时停止执行、全局快照时间轴与整卡/单项文件回滚、克隆看板与复制单卡。
  - 支持自动汇总看板改动与风险生成发布说明（含硬件点亮清单），以及可分享配方（JSON / 分享码 / 带二维码分享图 / 差异预览 / 单卡导入导出）。
- **厂商插件**：三星 Odin（`.tar.md5` / `.lz4`）、华为 `UPDATE.APP`（只读提取）、OPPO / 一加 / 真我 `OFP` / `OPS` / `OZIP`。
- **ADB 设备日志与排障**：
  - 支持内置 ADB 协议与官方 `adb.exe` 双后端、无线 ADB 配对/连接与常用地址收藏。
  - 支持只读拉取实机配置（`/system/build.prop`、`/vendor/build.prop`、`/vendor/etc/vintf/manifest.xml`）直接送去双包对比。
  - 实时抓取、离线日志回放、开机阶段耗时瀑布流（`init → vold → Zygote → SurfaceFlinger → SystemServer → 开机完成`）、SELinux `avc: denied` 自动提取 `.te` 与高/中/低风险分级、导出自动脱敏的排错求助报告（`.md`）。
- **自动化与更新维护**：表单 / YAML 双模式方案管线、多目录批量执行汇总、断点续做、诊断包导出、在线检查更新与原地安全替换。

## 可视化移植看板

顶栏「移植看板」提供四列自由编排看板（**输入 → 决策 → 修改 → 输出**），用于组织完整的固件移植步骤：

- **非固定流程**：执行顺序等于「列顺序 × 列内卡片顺序」。卡片支持自由增删、拖动排序、跨列移动、单独运行、单独跳过、勾选断点暂停与撤销/重做；运行中失败会停在对应卡，修好后可从该卡继续，每步自动留快照支持整卡或单项文件回滚（不删除用户外部文件）。
- **四套初始模板**：内置「同品牌跨机型」「跨品牌官改」「GSI 通刷」「空白看板」模板，载入后与自建看板完全相同，可任意增删改与克隆。
- **输入与决策**：支持导入供体包、目标底包、GSI 镜像、已有工程与外部文件；提供分区取舍双栏对照表（实时计算 `super` 空间，超限标红）、按文件分组的 `prop` 冲突双栏勾选与默认规则、XML 特性开关差异勾选。
- **修改与输出**：包含文件补丁（支持单项回滚与 ELF `.so` 缺失依赖体检）、`fstab` 对齐、VINTF 处理、SELinux 配置、应用精简、Root 注入、自定义脚本、`super` 重组、AVB 重签，以及线刷包 / 卡刷包 / DSU 包 / 分区镜像四种独立导出卡与发布说明生成卡（硬件点亮清单勾选 + 改动风险自动汇总生成 Markdown）。
- **配方分享与复现**：看板保存在 `OmniForge_Data\porting-boards\`（程序更新时完整保留）。导出配方会自动剔除本机绝对路径与固件本体，支持 JSON 文件、`OMNIFORGE-PORT-V1:...` 分享码文本、带看板缩略图与二维码的分享图 PNG 以及单卡导出；导入支持文件、拖放与粘贴文本，导入前预览差异，确认后作为独立副本（Fork）载入。

## 界面预览

### 工作台总览（IDE 布局 · 项目树 · 属性检查器 · 日志台）
![工作台总览](docs/images/overview.png)

### 可视化移植看板（四列自由编排 · 断点 · Super 空间预算）
![移植看板](docs/images/porting-board.png)

### 整包与 OTA（线刷包 · Payload.bin · sdat · 双包深度对比）
![整包与 OTA](docs/images/package-ota.png)

### 分区与 Super（智能解包 · 改动体检 · DTBO · Boot / Vendor_Boot）
![分区与 Super](docs/images/partitions-super.png)

### 改包与注入（Prop 联动编辑 · 精简 · 模块 · Root · 强开 ADB · 语义套件）
![改包与注入](docs/images/edit-inject.png)

### AVB 离线签名与刷前防卡米红黄绿灯总预检
![AVB 签名与刷前预检](docs/images/avb-signing.png)

### 厂商插件（三星 Odin · 华为 UPDATE.APP · OPPO OFP / OPS / OZIP）
![厂商插件](docs/images/vendor-plugins.png)

### ADB 设备日志（开机耗时瀑布流 · SELinux 策略提取 · 脱敏求助报告）
![ADB 设备日志](docs/images/adb-logs.png)

### 自动化方案管线（表单 / YAML 编辑器 · 多目录批量执行）
![自动化方案](docs/images/automation.png)

## 更新与数据

- **自动更新保留数据**：在「设置 → 程序版本与检查更新」中可查询新版并一键更新。更新前会先校验安装目录写权限与剩余磁盘空间，下载后强制核对 `SHA256SUMS.txt` 并校验包内结构；替换时**仅更新当前目录的 `OmniForge.exe` 与内置 `plugins\`**，完全保留 `OmniForge_Data\`（设置、工程、AVB 密钥库、移植看板、方案/配方、日志与用户自定义插件）及外部工程目录。若替换被杀软拦截或新版启动异常，会自动回滚旧版本并恢复更新前的设置与方案备份。
- **手动更新方法**：先完全退出 OmniForge（如最小化在托盘，请从托盘菜单退出），将新版 zip 里的 `OmniForge.exe` 和 `plugins\` 覆盖到当前程序目录，**保留 `OmniForge_Data\` 不要删除或覆盖**。
- **目录搬移与跨机迁移**：直接搬移整个程序文件夹后，原指向旧 `OmniForge_Data\` 的工程、日志与工具目录会在启动时自动重定位（用户显式改到外部目录的路径保持不变）；换机或重装可在设置页使用「导出迁移包 / 导入迁移包」迁移配置、方案与配方。
- **数据自愈与清理**：若 `settings.yaml` 损坏会自动备份为 `settings.yaml.bak-<时间戳>` 并以默认设置启动；设置页提供 `OmniForge_Data` 日志/报告/历史断点等缓存占用统计与一键安全清理，不会删除工程、方案、配方、设置和自定义插件。

## 能力边界

- 仅支持 Windows 11 x64。
- 生成的 `payload.bin` 为结构包，没有厂商 release-key 签名，官方 Recovery 和系统更新器不会接受。
- 移植看板导出的卡刷包内置标准 shell 格式 `update-binary` 安装脚本，需使用 TWRP / OrangeFox 等第三方 Recovery 刷入，官方 Recovery 不支持。
- `OZIP` 仅支持只读解密提取，不支持伪造官方加密回打包；修改后请以分区镜像形式导出。华为 `UPDATE.APP` 仅支持只读体检与提取，暂不支持回打包。
- `F2FS` 仅支持只读体检与提取。
- 刷前防卡米预检与 AVB 体检通过不代表真机必然开机，设备信任公钥、ARB / 防回滚值与厂商校验仍需自行核实。
- 插件是本机 `.exe` 程序，与主程序同权限，扫描时会被启动探测，只能放入可信插件。
- 程序未做代码签名，SmartScreen 拦截时点「更多信息 → 仍要运行」。

## 从源码构建

前置：Windows 11 x64、[Go](https://go.dev/dl/)（版本见 `go.mod`，脚本允许自动下载对应 toolchain）、[Node.js LTS](https://nodejs.org/)、[Git](https://git-scm.com/)。

```powershell
git clone https://github.com/asny374/OmniForge.git
cd OmniForge
.\scripts\build.ps1
```

`build.ps1` 会自动完成：前端 `npm ci` 与构建、Go 依赖下载与 `go mod vendor`、应用 `patches\*.patch` 依赖补丁、编译主程序与三个插件。首次运行需要联网拉依赖，之后可离线构建。

默认输出到桌面 `OmniForge-Program\`（`OmniForge.exe` + `plugins\*.exe`），可用 `-OutputDirectory` 指定其他目录：

```powershell
.\scripts\build.ps1 -OutputDirectory D:\OmniForge-Program
```

### 版本号注入

正式构建通过 `-Version` 注入版本号（支持 `v` 前缀，脚本会自动去掉 `v`）：

```powershell
.\scripts\build.ps1 -Version 2.0.1
```

不传 `-Version` 时，若当前 `HEAD` 存在版本 tag 则使用该 tag；否则显示 `0.0.0-dev+<短提交号>`（无 Git 信息时为 `0.0.0-dev`）。界面、日志和诊断包统一使用同一个注入版本。

> 若 PowerShell 执行策略为 `Restricted`，用 `powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1` 调用。

## 测试

```powershell
.\scripts\test.ps1
npm --prefix frontend ci
npm --prefix frontend run typecheck
npm --prefix frontend run format:check
npm --prefix frontend test
```

`test.ps1` 会自动准备 vendor 与补丁。主程序包用 `go:embed` 嵌入 `frontend/dist`，单独跑 `go vet ./...` 前需先构建一次前端。

## 源码结构

- `main.go` — Wails 桌面入口、系统托盘集成与全局拖拽支持
- `internal/core/` — 纯 Go 核心引擎（无 GUI 依赖）
- `internal/app/` — Wails 服务绑定、移植看板编排与任务调度
- `cmd/plugins/` — 三星 / 华为 / OPPO 独立插件
- `frontend/` — TypeScript + Vite + MD3 深色 IDE 前端界面
- `scripts/` — 环境、依赖准备、测试与构建脚本
- `patches/` — 对 Go 依赖的本地补丁，构建时自动应用到 vendor
- `docs/images/` — 项目界面预览截图
- `vendor/`、`.toolchain/`、`frontend/node_modules/`、`frontend/dist/` — 本地生成，不进仓库；`.toolchain/` 是可选的便携工具链，存在时脚本优先使用

## 许可证

本项目源码以 [GPL-3.0](LICENSE) 发布。内嵌第三方工具与依赖的许可证见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
