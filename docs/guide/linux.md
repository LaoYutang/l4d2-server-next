# Linux 部署

Linux 下推荐优先使用一键脚本。需要完全掌控配置时，可以使用 Docker Compose；已有 L4D2 服务端时，只运行管理器容器即可。

## 完整部署：一键脚本

适合新机器或多实例场景。脚本位于 `manifest/install/manage.sh`，支持安装、管理、更新和删除实例。

请使用 root 用户运行（普通用户可先执行 `sudo -i`），再运行以下命令：

```sh
bash <(curl -sL l4d2-manage.laoyutang.cn)
```

也可以使用 GitHub 官方源：

```sh
bash <(curl -sL https://raw.githubusercontent.com/LaoYutang/l4d2-server-next/master/manifest/install/manage.sh)
```

一键脚本当前版本为 **1.3.0**，独立于面板应用版本。配置确认接受 `Y` 和 `y`。`[Y/n]` 的空回车表示确认，`[y/N]` 的空回车表示取消。输入读取失败或关闭时会停止操作，不会当作默认确认。请保留上面的进程替换写法，不要改成 `curl … | bash`，否则脚本文本会占用交互输入。

目录创建、配置写入、进入部署目录或 Docker Compose 启动失败时，脚本会停止并保留原始错误输出，不再立即返回主菜单清屏。按错误提示修复后可重新运行。

脚本会生成 Docker Compose 配置，并持久化游戏数据、插件目录和管理器数据。已有实例配置和 Compose 文件可继续使用。重新保存实例配置或生成 Compose 文件时，脚本会省略旧的 Steam API Key 字段。

脚本默认从 `docker.cnb.cool` 拉取项目镜像；已有镜像源配置仍会继续使用。如需改用 Docker Hub 官方源，可以在“镜像管理 → 设置镜像加速源”中留空并保存。

安装完成后，请在系统防火墙和云服务器安全组中放行你在脚本中填写的游戏端口和管理后台端口。游戏端口需要 TCP/UDP，管理后台端口需要 TCP。

### 一键更新所有面板

主菜单仅在已有实例时显示 **8 一键更新所有面板**，仅在没有实例时显示 **9 一键安装启动**。

选择 **8** 会更新所有实例的面板，**已停止的面板也会启动**。面板重启可能中断下载、上传、导入和导出任务，请等任务完成后再操作。脚本只询问一次，在 `[y/N]` 提示处输入 `y` 确认，直接回车取消。

脚本按当前 `/data/l4d2/docker-compose.yaml` 中的面板镜像地址拉取镜像，相同地址只拉取一次。全部拉取成功后，脚本只对面板服务执行 `docker compose up`，不启停游戏服，不修改镜像源或配置，也不删除卷。原有的 **2 镜像管理 → 6 重建所有实例** 仍会处理整个项目，包括游戏服。

面板启动时，脚本最多检查 10 次就绪状态。连接暂时被拒绝时，脚本会静默重试。检查通过后会显示面板版本，连续 10 次失败才会提示错误。

所有面板通过验证后，脚本才会执行 `docker image prune -f`，清理**整台 Docker 主机**上的悬空镜像（dangling），可能涉及其他项目。拉取、启动或验证失败时会停止并跳过清理。如果只有清理失败，脚本会给出警告，面板更新仍然成功。

### 将实例数据保存到本地目录

在主菜单选择 **3 服务实例管理 → 1 添加新服务实例**，在 Bind 挂载提示处输入 `y`。只需填写一次**实例数据根目录**。直接回车使用默认路径，也可以输入其他宿主机绝对路径。路径可以含空格，输入时无需加引号。

以首个实例 `l4d2` 为例，默认目录如下。

| 数据 | 默认宿主机目录 | 容器内路径 |
| --- | --- | --- |
| 游戏文件、地图和游戏配置 | `/data/l4d2/instances/l4d2/game/` | 游戏服 `/l4d2/left4dead2`，面板 `/left4dead2` |
| 插件库 | `/data/l4d2/instances/l4d2/plugins/` | 面板 `/plugins` |
| 面板设置、授权、统计和备份记录 | `/data/l4d2/instances/l4d2/manager/` | 面板 `/data` |

请为每个实例使用独立的根目录。例如为第二个实例输入 `/mnt/ssd/l4d2-1`，脚本会直接在该目录下使用 `game/`、`plugins/` 和 `manager/`。确认创建后才会补建缺少的子目录，已有目录会直接复用。

已创建的实例继续使用原来的挂载路径，包括旧版本分别指定的三个目录。更新脚本或重新保存配置不会移动数据。

**删除实例时，默认保留绑定的本地目录。** 脚本会列出实例绑定的目录。确认删除实例后，只有存在绑定目录时，脚本才会询问是否同时清理这些目录 `[y/N]`。

- 直接回车或输入 `n` 会保留目录和文件，脚本仍会删除实例配置并尝试移除容器和三个 Docker 卷。
- 只有输入 `y` 或 `Y`，且容器和卷都已成功移除，脚本才会尝试清理本地目录及其内容。

脚本只清理本实例默认根目录下由脚本新建、且能核实仍为原目录的 `game/`、`plugins/` 和 `manager/`。自定义根目录下的子目录、复用的已有目录，以及共享、路径重叠、含挂载点或无法确认安全的目录都会跳过。

三个子目录全部删除后，脚本还会移除已空且独占的默认实例根目录，例如 `/data/l4d2/instances/l4d2/`。如果任一子目录未能删除，或根目录里还有其他文件（包括隐藏文件），根目录会保留。上一级 `instances/` 和其他实例不受影响。

从 1.2.2 起，其他实例的 Docker 网络命名空间挂载不会阻止清理无关目录。如果目录内仍有挂载、目录被其他挂载使用，或脚本无法核实挂载表，脚本会保留目录并显示原因。升级脚本不会自动清理此前删除实例时留下的目录。

**即使保留本地目录，普通卷中的数据也会随卷删除，请提前备份。**

- 旧版只绑定游戏和插件的实例仍使用原来的面板普通卷。更新脚本或重新保存配置不会迁移面板数据。
- 未开启 Bind 或使用菜单 **9 一键安装启动** 时，三个卷均为普通卷。

## 完整部署：Docker Compose

创建 `docker-compose.yaml`：

```yaml
volumes:
  l4d2-data:
  l4d2-plugins:
  l4d2-manager-data:

networks:
  l4d2-network:

services:
  l4d2:
    image: laoyutang/l4d2-pure:latest
    container_name: l4d2
    restart: unless-stopped
    ports:
      - "27015:27015"
      - "27015:27015/udp"
    volumes:
      - l4d2-data:/l4d2/left4dead2
      - /etc/localtime:/etc/localtime:ro
      - /etc/timezone:/etc/timezone:ro
    networks:
      - l4d2-network
    security_opt:
      - seccomp:unconfined
    environment:
      - L4D2_TICK=100
      - L4D2_VAC=false
      - L4D2_PORT=27015
      - L4D2_RCON_PASSWORD=请修改为强密码

  l4d2-manager:
    image: laoyutang/l4d2-manager-next:latest
    container_name: l4d2-manager
    restart: unless-stopped
    ports:
      - "27020:27020"
    volumes:
      - l4d2-data:/left4dead2
      - l4d2-plugins:/plugins
      - l4d2-manager-data:/data
      - /proc:/host/proc:ro
      - /etc/localtime:/etc/localtime:ro
      - /etc/timezone:/etc/timezone:ro
      - /var/run/docker.sock:/var/run/docker.sock
    environment:
      - L4D2_RESTART_BY_RCON=true
      - L4D2_MANAGER_PASSWORD=请修改为强密码
      - L4D2_RCON_URL=l4d2:27015
      - L4D2_RCON_PASSWORD=请与游戏服保持一致
      - L4D2_GAME_PATH=/left4dead2
    networks:
      - l4d2-network
```

启动：

```sh
docker compose up -d
```

Docker 29.3+ 默认 seccomp 配置会影响 32 位 `srcds_linux`，因此上面的游戏服容器保留了 `security_opt: seccomp:unconfined`。如果你确定使用的是更早版本 Docker，可以按实际情况移除。

## 更新游戏服务端

Docker 部署可以直接在游戏服容器中使用 SteamCMD 更新服务端文件：

```sh
docker exec l4d2 bash -lc 'cd /root/steamcmd && ./steamcmd.sh +@sSteamCmdForcePlatformType linux +force_install_dir /l4d2 +login anonymous +app_update 222860 validate +quit'
```

如果你的游戏服容器名不是 `l4d2`，请把命令中的 `l4d2` 替换为实际容器名。更新完成后建议重启游戏服容器：

```sh
docker restart l4d2
```

## 防火墙和安全组

公网服务器需要同时检查系统防火墙和云厂商安全组。以默认建议端口为例：

```sh
# ufw 示例
ufw allow 27015/tcp
ufw allow 27015/udp
ufw allow 27020/tcp
```

如果你使用 `firewalld`：

```sh
firewall-cmd --permanent --add-port=27015/tcp
firewall-cmd --permanent --add-port=27015/udp
firewall-cmd --permanent --add-port=27020/tcp
firewall-cmd --reload
```

如果脚本或 Compose 中使用了其他端口，请把示例中的 `27015` 和 `27020` 换成你的实际端口。多实例部署时，每个实例的游戏端口和管理端口都需要分别放行。

## 仅部署管理器 Linux

适合已经有游戏服务器，只需要 Web 面板接管地图、插件、RCON 和配置文件的情况。

```sh
docker run -d \
  --name l4d2-manager \
  --restart unless-stopped \
  --net host \
  -v /path/to/your/l4d2/left4dead2:/left4dead2 \
  -v l4d2-plugins:/plugins \
  -v l4d2-manager-data:/data \
  -v /proc:/host/proc:ro \
  -v /etc/localtime:/etc/localtime:ro \
  -v /etc/timezone:/etc/timezone:ro \
  -e L4D2_MANAGER_PORT=27020 \
  -e L4D2_MANAGER_PASSWORD=请修改为强密码 \
  -e L4D2_GAME_PATH=/left4dead2 \
  -e L4D2_RCON_URL=127.0.0.1:27015 \
  -e L4D2_RCON_PASSWORD=游戏服RCON密码 \
  -e L4D2_RESTART_BY_RCON=true \
  laoyutang/l4d2-manager-next:latest
```

把 `/path/to/your/l4d2/left4dead2` 替换成真实的 `left4dead2` 目录。该目录下应能看到 `addons/`、`cfg/`、`maps/` 等游戏目录。

## RCON 配置检查

管理器依赖 RCON 实现状态读取、切图、踢人、封禁、难度和模式切换。请确保游戏服 `server.cfg` 中存在：

```text
rcon_password "你的RCON密码"
```

并且管理器的 `L4D2_RCON_URL` 和 `L4D2_RCON_PASSWORD` 与游戏服一致。
