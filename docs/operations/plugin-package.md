# 插件包规范

面板的“上传插件”支持 ZIP、7z、RAR4 和 RAR5。选择文件时，扩展名须为 `.zip`、`.7z` 或 `.rar`，不区分大小写。管理器根据文件签名选择解压方式。例如，名为 `MyPlugin.zip` 的 RAR5 文件仍会按 RAR5 解压。

所有格式都使用下面两种目录结构。插件商店下载和“导出所有插件”仍使用 ZIP。

## 单插件包

将 `left4dead2/` 放在压缩包根目录。插件名称取自压缩包文件名，去掉最后一个扩展名。例如，`MyPlugin.zip`、`MyPlugin.7z` 和 `MyPlugin.rar` 都会导入为 `MyPlugin`。

```text
MyPlugin.zip
├── LICENSE
├── README.md
└── left4dead2/
    ├── addons/sourcemod/plugins/my_plugin.smx
    ├── addons/sourcemod/gamedata/my_plugin.txt
    └── cfg/sourcemod/my_plugin.cfg
```

## 多插件包

每个一级目录的名称就是插件名称。每个插件目录下都必须包含 `left4dead2/`，压缩包根目录只放插件目录。

```text
plugins-bundle.7z
├── PluginA/
│   ├── README.md
│   └── left4dead2/
│       └── addons/sourcemod/plugins/plugin_a.smx
└── PluginB/
    ├── readme.md
    └── left4dead2/
        ├── addons/sourcemod/plugins/plugin_b.smx
        └── cfg/sourcemod/plugin_b.cfg
```

## 推荐目录

常见路径：

```text
left4dead2/addons/sourcemod/plugins/*.smx
left4dead2/addons/sourcemod/configs/
left4dead2/addons/sourcemod/gamedata/
left4dead2/addons/sourcemod/translations/
left4dead2/cfg/sourcemod/*.cfg
```

放在 `left4dead2/cfg/sourcemod/` 下的 `.cfg` 文件会随插件启用复制到服务器，并在“插件配置”中作为可编辑配置项显示。

## NUT 插件包

纯 NUT 允许携带 CFG、EMS 配置和其他资源，例如：

```text
Demo.rar
├── README.md
└── left4dead2/
    ├── scripts/vscripts/mapspawn_addon.nut
    ├── scripts/vscripts/demo/main.nut
    ├── cfg/demo.cfg
    └── ems/demo/Settings.cfg
```

上传或下载后自动记录 `nut` 类型，启用时把非配置内容打包为 `addons/manager_nut_<ID>.vpk`，保留游戏目录内的相对路径。所有 `cfg/`、`ems/` 文件和其他路径中的 `.cfg` 均不打入 VPK，直接部署到对应位置；已有配置会保留，禁用也不会删除。

`FileToString("demo/Settings.cfg")` 对应外部 `left4dead2/ems/demo/Settings.cfg`，不是 `cfg/demo.cfg`。请按插件实际读取方式提供默认文件，不要为了打包移动配置或修改读取路径。将 EMS 配置放入独立的插件子目录，可让面板发现该目录内后续生成的文本配置。

如果同时存在 `.smx`，类型为 `mix`，整个插件沿用散装部署。包内已经包含 VPK 或地图时，不进行二次 VPK 封装。非入口脚本建议使用独立子目录，避免普通同名虚拟文件发生覆盖。

## README

插件根目录可以放 `.md` 说明文件，推荐命名为 `README.md` 或 `readme.md`。面板会把它作为插件详情显示；如果存在多个 `.md` 文件，会优先使用 `README.md`。

## 许可证

每个插件可以在 `left4dead2/` 旁放一个名为 `LICENSE` 的普通文件。多插件包中应放在各自的插件目录内，例如 `PluginA/LICENSE`。从商店下载、手动上传和导出时都会保留该文件。启用时只部署 `left4dead2/` 内的内容，根目录的许可证和说明文档留在插件库中。

## 手动上传限制

| 检查项 | 上限 |
| --- | --- |
| 每次上传的压缩包总大小 | 512 MiB |
| 每包文件和目录合计 | 20,000 项 |
| 包含隐含父目录的路径总数 | 40,000 条 |
| 单条路径 | 4,096 字节，最多 64 个路径分隔符 |
| 每包实际解压总大小 | 1 GiB |
| 7z、RAR 解压字典 | 64 MiB |
| 解压进程的内存限制 | 512 MiB（Windows 进程提交内存，Linux 数据段） |
| 每包解压时间 | 5 分钟 |

管理器会启动临时子进程解压插件包，无需额外安装 7-Zip 或 WinRAR。如果解压时超过字典或内存上限，可以用较小的压缩字典重新打包，或改用 ZIP。

- 每个插件根目录只允许 `left4dead2/`、`.md` 说明文件和名称完全匹配的 `LICENSE`。请移除 `readme.txt`、`LICENSE.txt` 等其他零散文件。
- 支持中文文件名，兼容 UTF-8 和 GBK 编码。面板会忽略 `__MACOSX/` 和 `.DS_Store`。
- 请使用未加密、未分卷的压缩包。包内只允许普通文件和目录，不能包含符号链接、硬链接等链接或特殊文件。绝对路径、包含 `..` 的上级目录路径和重复路径也会被拒绝。
- 管理器先在临时目录解压并检查整个包，再将插件加入插件库。包内任一插件校验失败或与已有插件重名，整个包都不会安装。一次选择多个压缩包时，每个包独立处理，成功的包会保留。
