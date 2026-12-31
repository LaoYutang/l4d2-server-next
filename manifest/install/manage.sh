#!/bin/bash
# ═══════════════════════════════════════════════════════════
#  L4D2 服务器管理工具
#  管理 Docker 环境、镜像拉取、多实例服务器部署
# ═══════════════════════════════════════════════════════════
set -o pipefail

# ─── 常量 ───
readonly SCRIPT_VERSION="1.3.0"
readonly BASE_DIR="/data/l4d2"
readonly CONFIG_DIR="${BASE_DIR}/.config"
readonly INSTANCE_DIR="${CONFIG_DIR}/instances"
readonly MIRROR_CONF="${CONFIG_DIR}/mirror.conf"
readonly COMPOSE_FILE="${BASE_DIR}/docker-compose.yaml"
readonly PROJECT_NAME="l4d2"
readonly DEFAULT_MIRROR="docker.cnb.cool"
readonly IMAGE_GAME="laoyutang/l4d2-pure:latest"
readonly IMAGE_MANAGER="laoyutang/l4d2-manager-next:latest"
readonly DEFAULT_GAME_PORT=27015
readonly DEFAULT_MANAGER_PORT=27020

# ─── 颜色 ───
readonly RED='\033[0;31m'
readonly GREEN='\033[0;32m'
readonly YELLOW='\033[1;33m'
readonly BLUE='\033[0;34m'
readonly CYAN='\033[0;36m'
readonly BOLD='\033[1m'
readonly DIM='\033[2m'
readonly NC='\033[0m'

# ═══════════════════════════════════════════
#  UI 工具函数
# ═══════════════════════════════════════════

print_banner() {
    echo -e "${CYAN}"
    echo "╔══════════════════════════════════════════════════════╗"
    echo "║                                                      ║"
    echo "║         L4D2 服务器管理工具  v${SCRIPT_VERSION}                  ║"
    echo "║                                                      ║"
    echo "╚══════════════════════════════════════════════════════╝"
    echo -e "${NC}"
}

print_section() {
    local title="$1"
    echo ""
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    echo -e "${BOLD}${CYAN}  $title${NC}"
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
}

# 计算字符串显示宽度（CJK 双宽字符计为 2，ASCII 计为 1）
# 公式：display_width = char_count + (byte_count - char_count) / 2
str_display_width() {
    local str="$1"
    local bytes chars
    bytes=$(printf '%s' "$str" | wc -c)
    chars=${#str}
    echo $(( chars + (bytes - chars) / 2 ))
}

print_menu_item() {
    local num="$1" text="$2" extra="${3:-}"
    if [[ -n "$extra" ]]; then
        local width pad
        width=$(str_display_width "$text")
        pad=$(( 24 - width ))
        [[ $pad -lt 1 ]] && pad=1
        printf "  ${CYAN}%s${NC}) %s%${pad}s ${DIM}%s${NC}\n" "$num" "$text" "" "$extra"
    else
        echo -e "  ${CYAN}${num}${NC}) ${text}"
    fi
}

print_success() { echo -e "  ${GREEN}✔ $1${NC}"; }
print_error()   { echo -e "  ${RED}✘ $1${NC}"; }
print_warn()    { echo -e "  ${YELLOW}⚠ $1${NC}"; }
print_info()    { echo -e "  ${BLUE}➜ $1${NC}"; }

# 致命错误后退出，避免返回菜单时清屏覆盖原始错误。
fatal_error() {
    print_error "$1" >&2
    print_info "操作已停止，保留上方错误信息；修复后请重新运行脚本。" >&2
    exit 1
}

require_root() {
    [[ "$(id -u)" == "0" ]] || fatal_error "请使用 root 用户运行；可先执行 sudo -i，再运行一键脚本。"
}

# 确认操作 (返回 0=是, 1=否；读取失败时退出)
confirm() {
    local prompt="$1" default="${2:-n}" answer
    local yn="y/N"
    [[ "$default" == "y" ]] && yn="Y/n"
    read -r -p "$(echo -e "  ${YELLOW}? ${NC}${prompt} [${yn}]: ")" answer || fatal_error "输入读取失败或已结束，已取消当前操作。"
    answer="${answer%$'\r'}"
    answer="${answer:-$default}"
    [[ "$answer" =~ ^[Yy]$ ]]
}

# 读取输入 (带默认值)
read_input() {
    local prompt="$1" default="$2" result
    if [[ -n "$default" ]]; then
        read -r -p "$(echo -e "  ${CYAN}▸ ${NC}${prompt} ${DIM}(默认: ${default})${NC}: ")" result || fatal_error "输入读取失败或已结束，已取消当前操作。"
        echo "${result:-$default}"
    else
        read -r -p "$(echo -e "  ${CYAN}▸ ${NC}${prompt}: ")" result || fatal_error "输入读取失败或已结束，已取消当前操作。"
        echo "$result"
    fi
}

# 读取密码 (带确认)
read_password() {
    local prompt="$1" pass1 pass2
    while true; do
        read -r -s -p "$(echo -e "  ${CYAN}▸ ${NC}${prompt}: ")" pass1 || fatal_error "输入读取失败或已结束，已取消当前操作。"
        echo >&2
        read -r -s -p "$(echo -e "  ${CYAN}▸ ${NC}请确认密码: ")" pass2 || fatal_error "输入读取失败或已结束，已取消当前操作。"
        echo >&2
        if [[ "$pass1" == "$pass2" ]]; then
            if [[ -z "$pass1" ]]; then
                print_error "密码不能为空" >&2
                continue
            fi
            printf '%s' "$pass1"
            return
        fi
        print_error "两次输入的密码不一致，请重新输入" >&2
    done
}

press_enter() {
    echo ""
    read -r -p "$(echo -e "  ${DIM}按 Enter 键继续...${NC}")" || fatal_error "输入已关闭，退出管理工具。"
}

# ═══════════════════════════════════════════
#  配置管理函数
# ═══════════════════════════════════════════

ensure_dirs() {
    mkdir -p "$CONFIG_DIR" "$INSTANCE_DIR" || fatal_error "无法创建配置目录：${INSTANCE_DIR}"
}

# 索引 → 实例名 (0=l4d2, 1=l4d2-1, 2=l4d2-2 ...)
get_instance_name() {
    local index="$1"
    if [[ "$index" -eq 0 ]]; then
        echo "l4d2"
    else
        echo "l4d2-${index}"
    fi
}

# 列出所有实例名（按索引顺序：l4d2, l4d2-1, l4d2-2 ...）
list_instance_names() {
    [[ -d "$INSTANCE_DIR" ]] || return
    local index=0
    while true; do
        local name
        name=$(get_instance_name "$index")
        if [[ -f "${INSTANCE_DIR}/${name}.conf" ]]; then
            echo "$name"
        else
            # 跳过空缺索引，但连续 3 个不存在则停止
            local gap=0
            for ((g=1; g<=3; g++)); do
                local next_name
                next_name=$(get_instance_name $((index + g)))
                if [[ -f "${INSTANCE_DIR}/${next_name}.conf" ]]; then
                    gap=1
                    break
                fi
            done
            [[ "$gap" -eq 0 ]] && break
        fi
        ((index++))
    done
}

# 统计实例数量
count_instances() {
    local count=0
    if [[ -d "$INSTANCE_DIR" ]]; then
        for conf in "$INSTANCE_DIR"/*.conf; do
            [[ -f "$conf" ]] && ((count++))
        done
    fi
    echo "$count"
}

# 获取下一个可用索引
get_next_instance_index() {
    local index=0
    while [[ -f "${INSTANCE_DIR}/$(get_instance_name $index).conf" ]]; do
        ((index++))
    done
    echo "$index"
}

# 保存实例配置 (使用 printf %q 安全转义)
save_instance_config() {
    local name="$1"
    local conf="${INSTANCE_DIR}/${name}.conf"
    {
        printf 'GAME_PORT=%s\n' "$GAME_PORT"
        printf 'MANAGER_PORT=%s\n' "$MANAGER_PORT"
        printf 'ADMIN_PASSWORD=%q\n' "$ADMIN_PASSWORD"
        printf 'RCON_PASSWORD=%q\n' "$RCON_PASSWORD"
        printf 'TICK=%s\n' "$TICK"
        printf 'VAC=%s\n' "$VAC"
        printf 'BIND_MOUNT=%s\n' "${BIND_MOUNT:-false}"
        printf 'BIND_DATA_DIR=%q\n' "${BIND_DATA_DIR:-}"
        printf 'BIND_PLUGINS_DIR=%q\n' "${BIND_PLUGINS_DIR:-}"
        printf 'BIND_MANAGER_DIR=%q\n' "${BIND_MANAGER_DIR:-}"
        printf 'BIND_DATA_ID=%q\n' "${BIND_DATA_ID:-}"
        printf 'BIND_PLUGINS_ID=%q\n' "${BIND_PLUGINS_ID:-}"
        printf 'BIND_MANAGER_ID=%q\n' "${BIND_MANAGER_ID:-}"
    } > "$conf" || fatal_error "保存实例配置失败：${conf}"
}

# 旧配置可能缺少全部或部分 Bind 字段，每次读取前都清空，避免沿用上一实例的路径。
load_instance_config() {
    GAME_PORT="" MANAGER_PORT="" ADMIN_PASSWORD="" RCON_PASSWORD="" TICK="" VAC=""
    BIND_MOUNT=false BIND_DATA_DIR="" BIND_PLUGINS_DIR="" BIND_MANAGER_DIR=""
    BIND_DATA_ID="" BIND_PLUGINS_ID="" BIND_MANAGER_ID=""
    # shellcheck source=/dev/null
    source "$1" || fatal_error "无法读取实例配置：$1"
}

# 加载镜像加速源配置
load_mirror() {
    MIRROR_URL="$DEFAULT_MIRROR"
    if [[ -f "$MIRROR_CONF" ]]; then
        # shellcheck source=/dev/null
        source "$MIRROR_CONF"
    fi
}

# 去除镜像源地址中的协议头
normalize_mirror_url() {
    local url="$1"
    url="${url#http://}"
    url="${url#https://}"
    echo "$url"
}

# 保存镜像加速源配置
save_mirror() {
    MIRROR_URL=$(normalize_mirror_url "$MIRROR_URL")
    printf 'MIRROR_URL=%q\n' "$MIRROR_URL" > "$MIRROR_CONF" || fatal_error "保存镜像源配置失败：${MIRROR_CONF}"
}

# 获取带加速源前缀的完整镜像名
get_image() {
    local image="$1"
    load_mirror
    local mirror_url
    mirror_url=$(normalize_mirror_url "$MIRROR_URL")
    if [[ -n "$mirror_url" ]]; then
        echo "${mirror_url}/${image}"
    else
        echo "$image"
    fi
}

# 检查端口是否已被其他实例使用
check_port_conflict() {
    local port="$1" skip_name="${2:-}"
    for conf in "$INSTANCE_DIR"/*.conf; do
        [[ -f "$conf" ]] || continue
        local conf_name
        conf_name=$(basename "$conf" .conf)
        [[ "$conf_name" == "$skip_name" ]] && continue
        local GAME_PORT MANAGER_PORT ADMIN_PASSWORD RCON_PASSWORD TICK VAC
        local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
        local BIND_DATA_ID BIND_PLUGINS_ID BIND_MANAGER_ID
        load_instance_config "$conf"
        if [[ "$GAME_PORT" == "$port" || "$MANAGER_PORT" == "$port" ]]; then
            echo "$conf_name"
            return 0
        fi
    done
    return 1
}

# ═══════════════════════════════════════════
#  Docker Compose 生成
# ═══════════════════════════════════════════

# 将任意字符串转义为 YAML 双引号字符串 (转义 \ 和 ")
# 生成 YAML 列表格式的环境变量行：      - KEY="value"
list_env() {
    local key="$1" val="$2"
    val="${val//\\/\\\\}"   # \ → \\
    val="${val//\"/\\\"}"   # " → \"
    printf '%s\n' "      - ${key}=${val}"
}

# 无绑定目录时保留原来的普通具名卷，包括旧版两目录实例的面板卷。
write_compose_volume() {
    local volume="$1" dir="$2"
    printf '  %s:\n' "$volume"
    [[ "$BIND_MOUNT" == "true" && -n "$dir" ]] || return 0
    [[ "$dir" != *[[:cntrl:]]* ]] || fatal_error "绑定目录含有控制字符：$volume"

    # YAML 单引号内用两个单引号表示字面量，Compose 用 $$ 表示字面量 $。
    dir=${dir//\'/\'\'}
    dir=${dir//\$/\$\$}
    printf '%s\n' "    driver: local" "    driver_opts:" "      type: none" "      o: bind"
    printf "      device: '%s'\n" "$dir"
}

generate_compose() {
    local instances name
    local GAME_PORT MANAGER_PORT ADMIN_PASSWORD RCON_PASSWORD TICK VAC
    local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
    local BIND_DATA_ID BIND_PLUGINS_ID BIND_MANAGER_ID
    instances=$(list_instance_names)

    if [[ -z "$instances" ]]; then
        rm -f "$COMPOSE_FILE" || fatal_error "无法移除空实例的 Compose 配置：${COMPOSE_FILE}"
        return
    fi

    local game_image manager_image
    game_image=$(get_image "$IMAGE_GAME")
    manager_image=$(get_image "$IMAGE_MANAGER")

    # 先检查所有实例的目录，避免无效路径导致原 Compose 被截断。
    local volumes
    volumes=$(
        printf '%s\n' "volumes:"
        for name in $instances; do
            load_instance_config "${INSTANCE_DIR}/${name}.conf"
            write_compose_volume "${name}-data" "$BIND_DATA_DIR"
            write_compose_volume "${name}-plugins" "$BIND_PLUGINS_DIR"
            write_compose_volume "${name}-manager-data" "$BIND_MANAGER_DIR"
        done
    ) || exit 1

    # 逐行写入，使用 printf '%s\n' 避免 echo -e 解释字符串内部的转义序列
    {
        printf '%s\n\n' "$volumes"
        printf '%s\n' "networks:"
        printf '%s\n' "  l4d2-network:"
        printf '\n'
        printf '%s\n' "services:"

        for name in $instances; do
            load_instance_config "${INSTANCE_DIR}/${name}.conf"

            printf '%s\n' "  ${name}:"
            printf '%s\n' "    image: ${game_image}"
            printf '%s\n' "    container_name: ${name}"
            printf '%s\n' "    restart: unless-stopped"
            printf '%s\n' "    ports:"
            printf '%s\n' "      - \"${GAME_PORT}:${GAME_PORT}\""
            printf '%s\n' "      - \"${GAME_PORT}:${GAME_PORT}/udp\""
            printf '%s\n' "    volumes:"
            printf '%s\n' "      - ${name}-data:/l4d2/left4dead2"
            printf '%s\n' "      - /etc/localtime:/etc/localtime:ro"
            printf '%s\n' "      - /etc/timezone:/etc/timezone:ro"
            printf '%s\n' "    networks:"
            printf '%s\n' "      - l4d2-network"
            printf '%s\n' "    security_opt:"
            printf '%s\n' "      - seccomp:unconfined # Docker 29.3+ 默认 seccomp 与 32 位 srcds 不兼容，低版本可省略此项"
            printf '%s\n' "    environment:"
            list_env "L4D2_TICK" "${TICK}"
            list_env "L4D2_VAC" "${VAC}"
            list_env "L4D2_PORT" "${GAME_PORT}"
            list_env "L4D2_RCON_PASSWORD" "${RCON_PASSWORD}"
            printf '%s\n' "    logging:"
            printf '%s\n' "      options:"
            printf '%s\n' "        max-size: \"50m\""
            printf '%s\n' "        max-file: \"3\""
            printf '\n'

            printf '%s\n' "  ${name}-manager:"
            printf '%s\n' "    image: ${manager_image}"
            printf '%s\n' "    container_name: ${name}-manager"
            printf '%s\n' "    restart: unless-stopped"
            printf '%s\n' "    ports:"
            printf '%s\n' "      - \"${MANAGER_PORT}:27020\""
            printf '%s\n' "    volumes:"
            printf '%s\n' "      - ${name}-data:/left4dead2"
            printf '%s\n' "      - ${name}-plugins:/plugins"
            printf '%s\n' "      - ${name}-manager-data:/data"
            printf '%s\n' "      - /var/run/docker.sock:/var/run/docker.sock"
            printf '%s\n' "      - /proc:/host/proc:ro"
            printf '%s\n' "      - /etc/localtime:/etc/localtime:ro"
            printf '%s\n' "      - /etc/timezone:/etc/timezone:ro"
            printf '%s\n' "    environment:"
            list_env "L4D2_CONTAINER_NAME" "${name}"
            list_env "L4D2_MANAGER_PASSWORD" "${ADMIN_PASSWORD}"
            list_env "L4D2_RCON_PASSWORD" "${RCON_PASSWORD}"
            list_env "L4D2_RCON_URL" "${name}:${GAME_PORT}"
            list_env "L4D2_GAME_PATH" "/left4dead2"
            printf '%s\n' "    networks:"
            printf '%s\n' "      - l4d2-network"
            printf '%s\n' "    logging:"
            printf '%s\n' "      options:"
            printf '%s\n' "        max-size: \"50m\""
            printf '%s\n' "        max-file: \"3\""
            printf '\n'
        done
    } > "$COMPOSE_FILE" || fatal_error "生成 Compose 配置失败：${COMPOSE_FILE}"

    print_success "docker-compose.yaml 已生成"
}

# ═══════════════════════════════════════════
#  Docker 管理函数
# ═══════════════════════════════════════════

check_docker() {
    command -v docker &>/dev/null
}

require_docker() {
    if ! check_docker; then
        print_error "Docker 未安装，请先在 [Docker 环境管理] 中安装"
        return 1
    fi
    return 0
}

install_docker() {
    if check_docker; then
        print_warn "Docker 已安装"
        docker --version
        return
    fi

    print_info "正在安装 Docker..."

    # 检测国内环境
    if curl -s --connect-timeout 5 ipinfo.io 2>/dev/null | grep -q '"country": "CN"'; then
        print_info "检测到国内环境，使用清华镜像源安装"
        export DOWNLOAD_URL="https://mirrors.tuna.tsinghua.edu.cn/docker-ce"
    fi

    local attempt
    for attempt in 1 2 3 4 5; do
        print_info "下载安装脚本 (第 ${attempt}/5 次)..."
        if curl -fsSL --connect-timeout 15 --retry 0 https://get.docker.com -o /tmp/get-docker.sh; then
            break
        fi
        if [[ $attempt -eq 5 ]]; then
            print_error "下载失败，已重试 5 次，请检查网络"
            return 1
        fi
        print_warn "下载失败，3 秒后重试..."
        sleep 3
    done
    if bash /tmp/get-docker.sh; then
        rm -f /tmp/get-docker.sh
        systemctl enable docker 2>/dev/null || true
        systemctl start docker 2>/dev/null || true
        print_success "Docker 安装完成"
        docker --version
    else
        rm -f /tmp/get-docker.sh
        print_error "Docker 安装失败，请检查网络或手动安装"
    fi
}

show_docker_status() {
    if ! check_docker; then
        print_error "Docker 未安装"
        return
    fi

    echo ""
    echo -e "  ${BOLD}Docker 版本${NC}"
    echo -n "    "; docker --version
    echo ""
    echo -e "  ${BOLD}Docker Compose 版本${NC}"
    echo -n "    "; docker compose version 2>/dev/null || print_error "Docker Compose 不可用"
    echo ""
    echo -e "  ${BOLD}服务状态${NC}"
    echo -n "    "; systemctl is-active docker 2>/dev/null || echo "无法获取 (非 systemd 环境)"
    echo ""
    echo -e "  ${BOLD}磁盘使用${NC}"
    docker system df 2>/dev/null | sed 's/^/    /'
}

# ═══════════════════════════════════════════
#  镜像管理函数
# ═══════════════════════════════════════════

pull_image() {
    local image="$1" display_name="$2"
    local full_image
    full_image=$(get_image "$image")

    # 如本地有相同镜像的其他 registry 标签，先静默迁移（不影响正常更新拉取）
    ensure_image_tag "$image" > /dev/null 2>&1 || true

    pull_image_ref "$full_image" "$display_name"
}

pull_image_ref() {
    local full_image="$1" display_name="$2"
    print_info "正在拉取 ${display_name}: ${full_image}"
    echo ""
    if docker pull "$full_image"; then
        echo ""
        print_success "${display_name} 拉取/更新成功"
    else
        echo ""
        print_error "${display_name} 拉取失败，请检查网络或镜像源配置"
        return 1
    fi
}

prune_dangling_images() {
    print_info "正在清理 dangling 镜像..."
    if docker image prune -f > /dev/null 2>&1; then
        print_success "dangling 镜像清理完成"
    else
        print_warn "dangling 镜像清理失败，可手动执行: docker image prune -f"
    fi
}

# 使用容器内的回环地址，避免宿主机端口映射、访问控制或 HTTP 代理影响探测。
verify_manager() {
    local service="$1" container="$2" expected="$3" state reply attempt max_attempts=10
    local version_pattern='^\{[[:space:]]*"version"[[:space:]]*:[[:space:]]*"([^"[:space:]]+)"[[:space:]]*\}$'

    state=$(docker inspect --format '{{.State.Status}} {{.Image}}' "$container") ||
        fatal_error "无法检查 [$service] 容器，已跳过镜像清理。"
    [[ "$state" == "running $expected" ]] ||
        fatal_error "[$service] 未运行或镜像不匹配（实际 $state，目标 $expected），已跳过镜像清理。"

    for ((attempt=1; attempt<=max_attempts; attempt++)); do
        if reply=$(
            # 面板启动时可能暂时拒绝连接，仅保留最后一次探测的原始错误。
            (( attempt == max_attempts )) || exec 2>/dev/null
            docker exec "$container" busybox wget -Y off -q -T 2 -O - --post-data='' \
                http://127.0.0.1:27020/getVersion
        ) && [[ "$reply" =~ $version_pattern ]]; then
            print_success "[$service] 已就绪，版本 ${BASH_REMATCH[1]}"
            return 0
        fi
        (( attempt == max_attempts )) || sleep 1
    done
    fatal_error "[$service] 未通过 /getVersion 就绪检查，已跳过镜像清理。请检查容器日志。"
}

update_all_managers() {
    require_docker || return 1
    [[ -f "$COMPOSE_FILE" ]] || fatal_error "未找到 Compose 配置：$COMPOSE_FILE"
    print_section "一键更新所有面板"
    print_warn "所有面板可能短暂中断，已停止的面板也会启动。游戏服保持原状。"
    print_warn "请先等待下载、上传、导入和导出任务完成，重启可能中断任务。"
    print_info "更新成功后将清理本机所有 dangling 镜像。"
    if ! confirm "确认更新所有面板" "n"; then
        print_warn "已取消更新"
        return 1
    fi

    cd "$BASE_DIR" || fatal_error "无法进入部署目录：$BASE_DIR"
    # 覆盖宿主环境可能启用的自动清理，避免 up 移除项目内的其他容器。
    local -x COMPOSE_REMOVE_ORPHANS=false
    local compose=(docker compose -f "$COMPOSE_FILE") managers=()
    local -A images=() image_ids=()
    local services service image container
    # 只处理有配置的面板。实例编号可能不连续，不能根据实例数量推算服务名。
    services=$("${compose[@]}" config --services) || fatal_error "无法解析 Compose 服务，已停止更新。"
    while IFS= read -r service; do
        [[ "$service" =~ ^l4d2(-[0-9]+)?-manager$ ]] || continue
        [[ -f "$INSTANCE_DIR/${service%-manager}.conf" ]] ||
            fatal_error "[$service] 缺少对应的实例配置，已停止更新。"
        managers+=("$service")
    done <<< "$services"
    if (( ${#managers[@]} == 0 || ${#managers[@]} != $(count_instances) )); then
        fatal_error "面板服务与实例配置不一致，请检查 $COMPOSE_FILE，已停止更新。"
    fi

    # 切换加速源时可以不同步 Compose，按各服务实际解析的镜像拉取。
    for service in "${managers[@]}"; do
        image=$("${compose[@]}" config --images "$service") ||
            fatal_error "无法解析 [$service] 的面板镜像，已停止更新。"
        [[ -n "$image" && "$image" != -* && "$image" != *[[:space:]]* ]] ||
            fatal_error "[$service] 未解析到唯一的面板镜像，已停止更新。"
        images[$service]="$image"
    done
    for service in "${managers[@]}"; do
        image=${images[$service]}
        [[ -z "${image_ids[$image]}" ]] || continue
        pull_image_ref "$image" "管理面板" || fatal_error "镜像拉取失败，未部署面板，已跳过镜像清理。"
        if ! image_ids[$image]=$(docker image inspect --format '{{.Id}}' "$image") || [[ -z "${image_ids[$image]}" ]]; then
            fatal_error "无法读取 $image 的镜像 ID，未部署面板，已跳过镜像清理。"
        fi
    done

    print_info "正在部署 ${#managers[@]} 个面板..."
    "${compose[@]}" up -d --no-deps --no-build --pull never "${managers[@]}" ||
        fatal_error "面板部署失败，已跳过镜像清理。请检查上方 Docker Compose 原始错误。"
    for service in "${managers[@]}"; do
        if ! container=$("${compose[@]}" ps -q "$service") || [[ -z "$container" || "$container" == *[[:space:]]* ]]; then
            fatal_error "未找到 [$service] 唯一运行中的容器，已跳过镜像清理。"
        fi
        image=${images[$service]}
        verify_manager "$service" "$container" "${image_ids[$image]}"
    done
    print_success "所有面板已更新并就绪"
    prune_dangling_images
}

show_image_info() {
    local image="$1" display_name="$2"
    local full_image
    full_image=$(get_image "$image")

    echo -e "  ${BOLD}${display_name}${NC}"
    echo -e "    镜像名: ${full_image}"
    if docker image inspect "$full_image" &>/dev/null; then
        local created size
        created=$(docker image inspect "$full_image" --format '{{.Created}}' 2>/dev/null | cut -dT -f1)
        size=$(docker image inspect "$full_image" --format '{{.Size}}' 2>/dev/null)
        size=$((size / 1024 / 1024))
        echo -e "    创建日期: ${GREEN}${created}${NC}"
        echo -e "    大小: ${GREEN}${size} MB${NC}"
    else
        echo -e "    状态: ${DIM}未拉取${NC}"
    fi
}

# 确保本地存在指定 registry 的镜像标签；如不存在，尝试从本地其他 registry 标签迁移
ensure_image_tag() {
    local image="$1"
    local full_image
    full_image=$(get_image "$image")

    # 已存在则无需操作
    if docker image inspect "$full_image" &>/dev/null; then
        return 0
    fi

    # 查找本地已有的相同镜像（匹配任何 registry 前缀）
    local existing_image
    existing_image=$(docker images --format "{{.Repository}}:{{.Tag}}" | grep -E "(^|/)${image}$" | head -1)

    if [[ -n "$existing_image" && "$existing_image" != "$full_image" ]]; then
        print_info "迁移镜像标签: ${existing_image} -> ${full_image}"
        docker tag "$existing_image" "$full_image"
        return 0
    fi

    return 1
}

# 批量迁移游戏服务器和管理面板镜像标签
migrate_image_tags() {
    ensure_image_tag "$IMAGE_GAME"
    ensure_image_tag "$IMAGE_MANAGER"
}

# ═══════════════════════════════════════════
#  实例管理函数
# ═══════════════════════════════════════════

# 提取脚本生成的服务或具名卷配置块
_get_compose_block() {
    local file="$1" name="$2"
    awk -v key="  ${name}:" '
        $0 == key { in_block=1; next }
        in_block && /^(  )?[a-zA-Z]/ { exit }
        in_block { print }
    ' "$file"
}

# 仅在缺少实例配置时，从本脚本生成的 Compose 恢复绑定目录。旧版 device 未加引号。
_get_compose_bind_dir() {
    local block dir
    block=$(_get_compose_block "$COMPOSE_FILE" "$1") || fatal_error "无法读取数据卷：$1"
    grep -qx '      o: bind' <<< "$block" || return 0
    dir=$(sed -n 's/^      device: //p' <<< "$block")
    if [[ "$dir" == \'*\' ]]; then
        dir=${dir:1:-1}
        dir=${dir//\'\'/\'}
        dir=${dir//\$\$/\$}
    fi
    [[ -n "$dir" && "$dir" != *[[:cntrl:]]* ]] || fatal_error "无法读取绑定目录：$1"
    printf '%s' "$dir"
}

# 从服务块内容中提取某个环境变量的值（自动去除行内注释和引号）
_get_compose_env() {
    local block="$1" varname="$2"
    echo "$block" | grep "${varname}=" \
        | sed "s/.*${varname}=//" \
        | sed 's/[[:space:]][[:space:]]*#.*//' \
        | tr -d '"' | tr -d "'" \
        | xargs 2>/dev/null \
        | head -1
}

# 尝试导入已有的 docker-compose.yaml 配置（支持多实例）
try_import_existing() {
    # 已有配置目录，无需导入
    if [[ -d "$INSTANCE_DIR" ]] && [[ "$(count_instances)" -gt 0 ]]; then
        return
    fi

    # 没有旧的 compose 文件，无需导入
    [[ -f "$COMPOSE_FILE" ]] || return

    print_info "检测到已有的 docker-compose.yaml，正在导入配置..."
    ensure_dirs

    # 检测镜像加速源（一次性全局检测）
    local image_line
    image_line=$(grep -m1 'l4d2-pure' "$COMPOSE_FILE" 2>/dev/null | sed 's/.*image: *//' | tr -d '"'"'" || echo "")
    if [[ "$image_line" == *"/"*"/"*"/"* ]]; then
        local mirror="${image_line%%/laoyutang/*}"
        mirror=$(normalize_mirror_url "$mirror")
        if [[ -n "$mirror" ]]; then
            MIRROR_URL="$mirror"
            save_mirror
            print_info "检测到镜像加速源: ${mirror}"
        fi
    fi

    # 发现所有游戏实例服务名（匹配 "  l4d2:" 或 "  l4d2-N:" 格式，排除 -manager）
    local instance_names
    instance_names=$(grep -E '^  l4d2(-[0-9]+)?:' "$COMPOSE_FILE" 2>/dev/null | sed -E 's/^  (.*):$/\1/')

    if [[ -z "$instance_names" ]]; then
        print_warn "未能从 docker-compose.yaml 中识别到实例，跳过导入"
        return
    fi

    # 先读完所有卷，避免后续实例的路径无效时仅导入部分实例。
    local imported=0 name suffix
    local -A bind_dirs=()
    for name in $instance_names; do
        for suffix in data plugins manager-data; do
            bind_dirs["$name-$suffix"]=$(_get_compose_bind_dir "$name-$suffix") || exit 1
        done
    done

    # Compose 只能恢复绑定路径，不能证明目录由本脚本创建。
    local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
    local BIND_DATA_ID="" BIND_PLUGINS_ID="" BIND_MANAGER_ID=""
    for name in $instance_names; do
        local game_block manager_block
        game_block=$(_get_compose_block "$COMPOSE_FILE" "$name")
        manager_block=$(_get_compose_block "$COMPOSE_FILE" "${name}-manager")

        BIND_MOUNT=false
        BIND_DATA_DIR=${bind_dirs[$name-data]}
        BIND_PLUGINS_DIR=${bind_dirs[$name-plugins]}
        BIND_MANAGER_DIR=${bind_dirs[$name-manager-data]}
        if [[ -n "$BIND_DATA_DIR" || -n "$BIND_PLUGINS_DIR" || -n "$BIND_MANAGER_DIR" ]]; then
            BIND_MOUNT=true
        fi

        GAME_PORT=$(_get_compose_env "$game_block" "L4D2_PORT")
        GAME_PORT="${GAME_PORT:-27015}"

        TICK=$(_get_compose_env "$game_block" "L4D2_TICK")
        TICK="${TICK:-100}"

        VAC=$(_get_compose_env "$game_block" "L4D2_VAC")
        VAC="${VAC:-false}"

        RCON_PASSWORD=$(_get_compose_env "$game_block" "L4D2_RCON_PASSWORD")

        ADMIN_PASSWORD=$(_get_compose_env "$manager_block" "L4D2_MANAGER_PASSWORD")

        # 面板端口：在 manager 服务块的 ports 中找 HOST_PORT:27020
        MANAGER_PORT=$(echo "$manager_block" | grep -oE '[0-9]+:27020' | cut -d: -f1 | head -1)
        MANAGER_PORT="${MANAGER_PORT:-27020}"

        save_instance_config "$name"
        print_success "已导入实例 [${name}]: 游戏端口 ${GAME_PORT}，面板端口 ${MANAGER_PORT}"

        # 迁移旧版软链接：删除旧的 addons/cfg 链接，建立 left4dead2 链接
        if [[ "$name" == "l4d2" ]]; then
            local old_addons="${BASE_DIR}/addons"
            local old_cfg="${BASE_DIR}/cfg"
            if [[ -L "$old_addons" ]] || [[ -L "$old_cfg" ]]; then
                rm -f "$old_addons" "$old_cfg"
                print_info "已移除旧版 addons/cfg 软链接"
            fi
            create_symlinks "$name"
            print_info "已创建 left4dead2 软链接"
        fi

        ((imported++))
    done

    if [[ $imported -gt 0 ]]; then
        print_success "共导入 ${imported} 个实例配置"
        generate_compose
    fi
}

# 一键安装启动（首次快捷入口）
quick_setup() {
    local BIND_MOUNT=false BIND_DATA_DIR="" BIND_PLUGINS_DIR="" BIND_MANAGER_DIR=""
    local BIND_DATA_ID="" BIND_PLUGINS_ID="" BIND_MANAGER_ID=""
    clear
    print_banner
    print_section "一键安装启动"
    echo ""

    # ── Step 1: 安装 Docker ──
    if ! check_docker; then
        print_info "Step 1/3  安装 Docker"
        echo ""
        install_docker
        echo ""
        if ! check_docker; then
            print_error "Docker 安装失败，无法继续"
            press_enter
            return
        fi
    else
        print_success "Step 1/3  Docker 已安装，跳过"
        echo ""
    fi

    # ── Step 2: 配置镜像加速源 ──
    load_mirror
    print_info "Step 2/3  配置镜像加速源"
    echo ""
    if [[ -n "$MIRROR_URL" ]]; then
        echo -e "  当前加速源: ${GREEN}${MIRROR_URL}${NC}"
        if ! confirm "是否修改加速源" "n"; then
            true  # 保持不变
        else
            local new_mirror
            new_mirror=$(read_input "输入加速源地址 (留空使用官方源)" "$MIRROR_URL") || exit 1
            MIRROR_URL="$new_mirror"
            save_mirror
        fi
    else
        echo -e "  默认加速源: ${GREEN}${DEFAULT_MIRROR}${NC}"
        local new_mirror
        new_mirror=$(read_input "镜像加速源 (回车使用默认)" "$DEFAULT_MIRROR") || exit 1
        MIRROR_URL="${new_mirror:-$DEFAULT_MIRROR}"
        save_mirror
    fi
    echo ""

    # ── Step 3: 配置并启动首个实例 ──
    print_info "Step 3/3  配置服务实例"
    echo ""

    # 管理密码
    ADMIN_PASSWORD=$(read_password "请设置管理密码") || exit 1
    echo ""

    # 游戏端口
    GAME_PORT=$(read_input "游戏端口" "$DEFAULT_GAME_PORT") || exit 1

    # 管理面板端口
    MANAGER_PORT=$(read_input "管理面板端口" "$DEFAULT_MANAGER_PORT") || exit 1

    # Tick 率
    echo ""
    echo -e "  ${BOLD}Tick 率:${NC}"
    print_menu_item "1" "30  tick"
    print_menu_item "2" "60  tick"
    print_menu_item "3" "100 tick" "推荐"
    print_menu_item "4" "128 tick"
    local tick_choice
    tick_choice=$(read_input "选择 Tick 率" "3") || exit 1
    case "$tick_choice" in
        1) TICK=30 ;;
        2) TICK=60 ;;
        4) TICK=128 ;;
        *) TICK=100 ;;
    esac

    VAC="false"
    RCON_PASSWORD=$(tr -dc 'A-Za-z0-9' </dev/urandom | head -c 16)

    # 确认
    local name="l4d2"
    echo ""
    print_section "配置确认"
    echo ""
    echo -e "  实例名称:      ${BOLD}${name}${NC}"
    echo -e "  游戏端口:      ${BOLD}${GAME_PORT}${NC}"
    echo -e "  管理面板端口:  ${BOLD}${MANAGER_PORT}${NC}"
    echo -e "  Tick 率:       ${BOLD}${TICK}${NC}"
    echo -e "  RCON 密码:     ${BOLD}${RCON_PASSWORD}${NC} ${DIM}(自动生成)${NC}"
    echo ""

    if ! confirm "确认并开始安装" "y"; then
        print_warn "已取消"
        press_enter
        return
    fi

    save_instance_config "$name"
    generate_compose

    echo ""
    cd "$BASE_DIR" || fatal_error "无法进入部署目录：${BASE_DIR}"
    print_info "正在拉取镜像并启动服务 (首次启动需拉取镜像，请耐心等待)..."
    echo ""
    if docker compose up -d; then
        create_symlinks "$name"
        echo ""
        print_success "安装完成！"
        echo ""
        echo -e "  ${GREEN}游戏地址:${NC}  服务器IP:${BOLD}${GAME_PORT}${NC}"
        echo -e "  ${GREEN}管理面板:${NC}  http://服务器IP:${BOLD}${MANAGER_PORT}${NC}"
    else
        echo ""
        fatal_error "启动失败，请检查上方 Docker Compose 原始错误；配置已保存，可修复后重试。"
    fi
    press_enter
}

# local 驱动需要宿主机绝对路径。路径按原文读取，不展开变量或反斜杠。
read_bind_root() {
    local dir resolved
    dir=$(read_input "实例数据根目录" "$1") || exit 1
    dir=${dir%$'\r'}
    dir=${dir:-$1}
    while [[ "$dir" == */ ]]; do
        dir=${dir%/}
    done
    if [[ "$dir" != /* || "$dir" == *[[:cntrl:]]* ]] ||
        ! resolved=$(realpath -m -- "$dir") || [[ "$resolved" == / ]]; then
        fatal_error "实例数据根目录需要不含控制字符的绝对路径，不能使用系统根目录 /。"
    fi
    printf '%s' "$dir"
}

# 记录设备号、inode 和创建时间，避免目录被替换后误删。无法获取创建时间时不认领。
bind_dir_id() {
    local identity
    identity=$(TZ=UTC0 stat -c '%d:%i:%w' -- "$1") || return 1
    [[ -n "$identity" && "$identity" != *:- ]] || return 1
    printf '%s' "$identity"
}

# 只有独立 mkdir 成功的默认叶目录可供以后清理。不要向空目录写标记，避免影响 Docker 初始化。
prepare_bind_dir() {
    local dir="$1" expected="$2"
    if [[ "$dir" != "$expected" || -d "$dir" ]]; then
        mkdir -p -- "$dir" || fatal_error "创建 bind 挂载目录失败。"
        return
    fi
    if ! mkdir -p -- "${dir%/*}" || ! mkdir -- "$dir"; then
        fatal_error "创建 bind 挂载目录失败。"
    fi
    if [[ "$(realpath -e -- "$dir")" == "$dir" ]]; then
        bind_dir_id "$dir" || true
    fi
}

# 添加新实例
add_instance() {
    require_docker || return

    local index
    index=$(get_next_instance_index)
    local name
    name=$(get_instance_name "$index")

    # 计算建议端口
    local suggest_game=$DEFAULT_GAME_PORT
    local suggest_manager=$DEFAULT_MANAGER_PORT
    if [[ "$index" -gt 0 ]]; then
        suggest_game=$((DEFAULT_GAME_PORT + index * 10))
        suggest_manager=$((DEFAULT_MANAGER_PORT + index * 10))
    fi

    print_section "添加新服务实例 [${name}]"
    echo ""

    # ── 1. 管理密码 ──
    ADMIN_PASSWORD=$(read_password "请设置管理密码") || exit 1
    echo ""

    # ── 2. 端口 ──
    while true; do
        GAME_PORT=$(read_input "游戏端口" "$suggest_game") || exit 1
        local conflict
        if conflict=$(check_port_conflict "$GAME_PORT"); then
            print_error "端口 ${GAME_PORT} 已被实例 [${conflict}] 使用"
            continue
        fi
        break
    done

    while true; do
        MANAGER_PORT=$(read_input "管理面板端口" "$suggest_manager") || exit 1
        local conflict
        if conflict=$(check_port_conflict "$MANAGER_PORT"); then
            print_error "端口 ${MANAGER_PORT} 已被实例 [${conflict}] 使用"
            continue
        fi
        if [[ "$MANAGER_PORT" == "$GAME_PORT" ]]; then
            print_error "面板端口不能与游戏端口相同"
            continue
        fi
        break
    done

    # ── 3. Tick 率 ──
    echo ""
    echo -e "  ${BOLD}Tick 率设置:${NC}"
    print_menu_item "1" "30  tick"
    print_menu_item "2" "60  tick"
    print_menu_item "3" "100 tick" "推荐"
    print_menu_item "4" "128 tick"
    local tick_choice
    tick_choice=$(read_input "选择 Tick 率" "3") || exit 1
    case "$tick_choice" in
        1) TICK=30 ;;
        2) TICK=60 ;;
        4) TICK=128 ;;
        *) TICK=100 ;;
    esac

    # ── 4. VAC ──
    echo ""
    if confirm "是否开启 VAC 验证" "n"; then
        VAC="true"
    else
        VAC="false"
    fi

    # ── 5. 具名卷 bind 模式 ──
    echo ""
    echo -e "  ${YELLOW}⚠  高级选项：Bind 挂载模式${NC}"
    echo -e "  ${DIM}请为每个实例指定独立的根目录（绝对路径），脚本会在其下使用 game、plugins 和 manager 三个子目录。${NC}"
    echo -e "  ${DIM}确认后创建缺少的目录，已有目录会直接复用。删除实例默认保留绑定目录及其内容。${NC}"
    echo -e "  ${DIM}如无特殊需求（如独立数据盘），请直接回车跳过${NC}"
    local BIND_MOUNT=false BIND_DATA_DIR="" BIND_PLUGINS_DIR="" BIND_MANAGER_DIR=""
    local BIND_DATA_ID="" BIND_PLUGINS_ID="" BIND_MANAGER_ID=""
    local default_root="${BASE_DIR}/instances/${name}" instance_root
    if confirm "是否启用 bind 挂载（不了解请选 N）" "n"; then
        BIND_MOUNT="true"
        instance_root=$(read_bind_root "$default_root") || exit 1
        BIND_DATA_DIR="$instance_root/game"
        BIND_PLUGINS_DIR="$instance_root/plugins"
        BIND_MANAGER_DIR="$instance_root/manager"
    fi

    # ── 6. 自动生成 RCON 密码 ──
    RCON_PASSWORD=$(tr -dc 'A-Za-z0-9' </dev/urandom | head -c 16)

    # ── 7. 确认 ──
    print_section "配置确认 [${name}]"
    echo ""
    echo -e "  实例名称:      ${BOLD}${name}${NC}"
    echo -e "  游戏端口:      ${BOLD}${GAME_PORT}${NC}"
    echo -e "  管理面板端口:  ${BOLD}${MANAGER_PORT}${NC}"
    echo -e "  Tick 率:       ${BOLD}${TICK}${NC}"
    echo -e "  VAC 验证:      ${BOLD}${VAC}${NC}"
    echo -e "  RCON 密码:     ${BOLD}${RCON_PASSWORD}${NC} ${DIM}(自动生成)${NC}"
    if [[ "$BIND_MOUNT" == "true" ]]; then
        printf '  Bind 游戏目录: %s\n' "$BIND_DATA_DIR"
        printf '  Bind 插件目录: %s\n' "$BIND_PLUGINS_DIR"
        printf '  Bind 面板目录: %s\n' "$BIND_MANAGER_DIR"
    fi
    echo ""

    if ! confirm "确认创建此实例" "y"; then
        print_warn "已取消"
        return
    fi

    # ── 保存配置 ──
    if [[ "$BIND_MOUNT" == "true" ]]; then
        BIND_DATA_ID=$(prepare_bind_dir "$BIND_DATA_DIR" "$default_root/game") || exit 1
        BIND_PLUGINS_ID=$(prepare_bind_dir "$BIND_PLUGINS_DIR" "$default_root/plugins") || exit 1
        BIND_MANAGER_ID=$(prepare_bind_dir "$BIND_MANAGER_DIR" "$default_root/manager") || exit 1
    fi
    save_instance_config "$name"
    print_success "实例配置已保存"
    generate_compose

    # ── 部署 ──
    print_section "部署实例 [${name}]"
    echo ""
    cd "$BASE_DIR" || fatal_error "无法进入部署目录：${BASE_DIR}"
    print_info "正在启动服务 (首次启动需拉取镜像，请耐心等待)..."
    echo ""
    if docker compose up -d; then
        create_symlinks "$name"
        echo ""
        print_success "实例 [${name}] 已创建并启动"
        echo ""
        echo -e "  ${GREEN}游戏地址:${NC}  服务器IP:${BOLD}${GAME_PORT}${NC}"
        echo -e "  ${GREEN}管理面板:${NC}  http://服务器IP:${BOLD}${MANAGER_PORT}${NC}"
    else
        echo ""
        fatal_error "启动失败，请检查上方 Docker Compose 原始错误；配置已保存，可修复后重试。"
    fi
}

# 创建便捷软链接 (指向 left4dead2 整个目录)
create_symlinks() {
    local name="$1"
    local volume_prefix="${PROJECT_NAME}_${name}"

    if [[ "$name" == "l4d2" ]]; then
        # 第一个实例：链接到 /data/l4d2/ 根目录 (兼容旧版)
        ln -sf "/var/lib/docker/volumes/${volume_prefix}-data/_data" "${BASE_DIR}/left4dead2" 2>/dev/null || true
    else
        # 后续实例：链接名为 left4dead2-N（与实例名 l4d2-N 对应）
        local link_name
        link_name="left4dead2-${name#l4d2-}"
        ln -sf "/var/lib/docker/volumes/${volume_prefix}-data/_data" "${BASE_DIR}/${link_name}" 2>/dev/null || true
    fi
}

# 选择实例 (通用选择器，返回实例名；所有展示输出到 stderr，仅实例名输出到 stdout)
select_instance() {
    local prompt="${1:-选择实例}"
    local instances
    instances=$(list_instance_names)

    if [[ -z "$instances" ]]; then
        print_warn "当前没有任何服务实例" >&2
        return 1
    fi

    echo "" >&2
    local i=1
    local instance_array=()
    for name in $instances; do
        local GAME_PORT MANAGER_PORT ADMIN_PASSWORD RCON_PASSWORD TICK VAC
        local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
        local BIND_DATA_ID BIND_PLUGINS_ID BIND_MANAGER_ID
        load_instance_config "${INSTANCE_DIR}/${name}.conf"
        print_menu_item "$i" "[${name}]" "游戏:${GAME_PORT} 面板:${MANAGER_PORT}" >&2
        instance_array+=("$name")
        ((i++))
    done
    print_menu_item "0" "返回" >&2
    echo "" >&2

    local choice
    read -r -p "$(echo -e "  ${CYAN}▸ ${NC}${prompt}: ")" choice >&2 || fatal_error "输入读取失败或已结束，已取消当前操作。"

    if [[ "$choice" == "0" || -z "$choice" ]]; then
        return 1
    fi

    local idx=$((choice - 1))
    if [[ $idx -lt 0 || $idx -ge ${#instance_array[@]} ]]; then
        print_error "无效的选择" >&2
        return 1
    fi

    printf '%s' "${instance_array[$idx]}"
}

# 修改实例配置
# 修改实例 - 游戏服务器子菜单
_edit_game_server() {
    local target="$1"
    # 使用 nameref 引用外层变量
    while true; do
        clear
        print_banner
        print_section "修改游戏服务器设置 [${target}]"
        echo ""
        echo -e "  ${CYAN}当前配置:${NC}"
        echo -e "    游戏端口:  ${BOLD}${GAME_PORT}${NC}"
        echo -e "    Tick 率:   ${BOLD}${TICK}${NC}"
        echo -e "    VAC 验证:  ${BOLD}${VAC}${NC}"
        echo ""
        print_menu_item "1" "修改游戏端口"        "当前: ${GAME_PORT}"
        print_menu_item "2" "修改 Tick 率"        "当前: ${TICK}"
        print_menu_item "3" "修改 VAC 验证"       "当前: ${VAC}"
        echo ""
        print_menu_item "0" "返回"
        echo ""

        local choice
        choice=$(read_input "请选择" "0") || exit 1

        case "$choice" in
            1)
                echo ""
                echo -e "  ${DIM}当前游戏端口: ${BOLD}${GAME_PORT}${NC}"
                while true; do
                    local input
                    input=$(read_input "输入新端口" "$GAME_PORT") || exit 1
                    if [[ "$input" == "$GAME_PORT" ]]; then
                        break
                    fi
                    local conflict
                    if conflict=$(check_port_conflict "$input" "$target"); then
                        print_error "端口 ${input} 已被实例 [${conflict}] 使用"
                        continue
                    fi
                    GAME_PORT="$input"
                    print_success "游戏端口已设为 ${GAME_PORT}"
                    break
                done
                press_enter ;;
            2)
                echo ""
                echo -e "  ${DIM}当前 Tick 率: ${BOLD}${TICK}${NC}"
                echo ""
                print_menu_item "1" "30  tick"
                print_menu_item "2" "60  tick"
                print_menu_item "3" "100 tick" "推荐"
                print_menu_item "4" "128 tick"
                print_menu_item "0" "不修改"
                echo ""
                local tc
                tc=$(read_input "选择" "0") || exit 1
                case "$tc" in
                    1) TICK=30;  print_success "Tick 率已设为 30" ;;
                    2) TICK=60;  print_success "Tick 率已设为 60" ;;
                    3) TICK=100; print_success "Tick 率已设为 100" ;;
                    4) TICK=128; print_success "Tick 率已设为 128" ;;
                esac
                press_enter ;;
            3)
                echo ""
                echo -e "  ${DIM}当前 VAC 验证: ${BOLD}${VAC}${NC}"
                echo ""
                if confirm "是否开启 VAC 验证" "$([[ "$VAC" == "true" ]] && echo y || echo n)"; then
                    VAC="true"
                else
                    VAC="false"
                fi
                print_success "VAC 验证已设为 ${VAC}"
                press_enter ;;
            0) return ;;
            *) print_error "无效选择"; press_enter ;;
        esac
    done
}

# 修改实例 - 管理面板子菜单
_edit_manager() {
    local target="$1"
    while true; do
        clear
        print_banner
        print_section "修改管理面板设置 [${target}]"
        echo ""
        echo -e "  ${CYAN}当前配置:${NC}"
        echo -e "    面板端口:      ${BOLD}${MANAGER_PORT}${NC}"
        echo ""
        print_menu_item "1" "修改面板端口"        "当前: ${MANAGER_PORT}"
        print_menu_item "2" "修改管理密码"        "当前已设置"
        echo ""
        print_menu_item "0" "返回"
        echo ""

        local choice
        choice=$(read_input "请选择" "0") || exit 1

        case "$choice" in
            1)
                echo ""
                echo -e "  ${DIM}当前面板端口: ${BOLD}${MANAGER_PORT}${NC}"
                while true; do
                    local input
                    input=$(read_input "输入新端口" "$MANAGER_PORT") || exit 1
                    if [[ "$input" == "$MANAGER_PORT" ]]; then
                        break
                    fi
                    local conflict
                    if conflict=$(check_port_conflict "$input" "$target"); then
                        print_error "端口 ${input} 已被实例 [${conflict}] 使用"
                        continue
                    fi
                    if [[ "$input" == "$GAME_PORT" ]]; then
                        print_error "面板端口不能与游戏端口 ${GAME_PORT} 相同"
                        continue
                    fi
                    MANAGER_PORT="$input"
                    print_success "面板端口已设为 ${MANAGER_PORT}"
                    break
                done
                press_enter ;;
            2)
                echo ""
                local p1 p2
                read -r -s -p "$(echo -e "  ${CYAN}▸ ${NC}输入新密码: ")" p1 || fatal_error "输入读取失败或已结束，已取消当前操作。"; echo >&2
                if [[ -z "$p1" ]]; then
                    print_warn "密码为空，保持不变"
                else
                    read -r -s -p "$(echo -e "  ${CYAN}▸ ${NC}确认新密码: ")" p2 || fatal_error "输入读取失败或已结束，已取消当前操作。"; echo >&2
                    if [[ "$p1" != "$p2" ]]; then
                        print_error "两次输入不一致，密码保持不变"
                    else
                        ADMIN_PASSWORD="$p1"
                        print_success "管理密码已更新"
                    fi
                fi
                press_enter ;;
            0) return ;;
            *) print_error "无效选择"; press_enter ;;
        esac
    done
}

# 修改实例配置入口
edit_instance() {
    require_docker || return

    print_section "修改服务实例配置"

    local target
    target=$(select_instance "选择要修改的实例") || return

    # 加载当前配置到局部变量
    local GAME_PORT MANAGER_PORT ADMIN_PASSWORD RCON_PASSWORD TICK VAC
    local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
    local BIND_DATA_ID BIND_PLUGINS_ID BIND_MANAGER_ID
    load_instance_config "${INSTANCE_DIR}/${target}.conf"

    while true; do
        clear
        print_banner
        print_section "修改实例 [${target}]"
        echo ""
        echo -e "  ${CYAN}当前概览:${NC}"
        echo -e "    游戏端口: ${BOLD}${GAME_PORT}${NC}   Tick: ${BOLD}${TICK}${NC}   VAC: ${BOLD}${VAC}${NC}"
        echo -e "    面板端口: ${BOLD}${MANAGER_PORT}${NC}"
        echo ""
        print_menu_item "1" "游戏服务器设置"   "端口 / Tick / VAC"
        print_menu_item "2" "管理面板设置"     "端口 / 密码"
        echo ""
        print_menu_item "s" "保存并重启实例"
        print_menu_item "0" "放弃并返回"
        echo ""

        local choice
        choice=$(read_input "请选择" "0") || exit 1

        case "$choice" in
            1) _edit_game_server "$target" ;;
            2) _edit_manager "$target" ;;
            s|S)
                if ! confirm "确认保存配置并重启实例 [${target}]" "y"; then
                    print_warn "已取消，继续编辑"
                    press_enter
                    continue
                fi
                save_instance_config "$target"
                print_success "配置已保存"
                generate_compose
                cd "$BASE_DIR" || fatal_error "无法进入部署目录：${BASE_DIR}"
                print_info "正在重启实例 [${target}]..."
                echo ""
                if docker compose up -d; then
                    echo ""
                    print_success "实例 [${target}] 已更新并重启"
                else
                    echo ""
                    fatal_error "重启失败，请检查上方 Docker Compose 原始错误；配置已保存，可修复后重试。"
                fi
                press_enter
                return ;;
            0) print_warn "已放弃修改"; return ;;
            *) print_error "无效选择"; press_enter ;;
        esac
    done
}

# 两条规范路径相同或互为父子时，不能独立清理。
paths_overlap() {
    [[ "$1/" == "${2%/}/"* || "$2/" == "${1%/}/"* ]]
}

# 不依赖实例编号连续性，同时检查未启动的实例和其余 Docker 卷、容器。
other_bind_paths() {
    local conf item ids path
    local GAME_PORT MANAGER_PORT ADMIN_PASSWORD RCON_PASSWORD TICK VAC
    local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
    local BIND_DATA_ID BIND_PLUGINS_ID BIND_MANAGER_ID
    for conf in "$INSTANCE_DIR"/*.conf; do
        [[ -e "$conf" || -L "$conf" ]] || continue
        [[ -f "$conf" && ! -L "$conf" ]] || return 1
        load_instance_config "$conf"
        [[ "$BIND_MOUNT" == true ]] || continue
        for path in "$BIND_DATA_DIR" "$BIND_PLUGINS_DIR" "$BIND_MANAGER_DIR"; do
            [[ "$path" != *[[:cntrl:]]* ]] || return 1
            [[ -z "$path" ]] || printf '%s\n' "$path"
        done
    done

    ids=$(docker volume ls -q) || return 1
    for item in $ids; do
        docker volume inspect --format '{{with .Options}}{{with .device}}{{.}}{{end}}{{end}}' "$item" || return 1
    done
    ids=$(docker ps -aq) || return 1
    for item in $ids; do
        docker inspect --format '{{range .Mounts}}{{if .Source}}{{println .Source}}{{end}}{{end}}' --type container "$item" || return 1
    done
    return 0
}

bind_path_exclusive() {
    local dir="$1" others="$2" path resolved
    while IFS= read -r path; do
        [[ -n "$path" ]] || continue
        [[ "$path" == /* ]] || return 1
        resolved=$(realpath -m -- "$path") || return 1
        if paths_overlap "$dir" "$path" || paths_overlap "$dir" "$resolved"; then
            return 1
        fi
    done <<< "$others"
    return 0
}

read_mountinfo() {
    cat /proc/self/mountinfo
}

# -xdev 无法识别同一文件系统内的 Bind。检查目录本身和子挂载，也检查被绑定到别处的源。
# 校验失败时输出原因，调用方保留目录。
bind_path_unmounted() {
    local dir="$1" info id dev root point rest base="" filesystem="" source="" key
    local -A roots=()
    info=$(read_mountinfo) || { printf '无法读取挂载表'; return 1; }
    while read -r id _ dev root point rest; do
        [[ "$id" =~ ^[0-9]+$ && "$dev" =~ ^[0-9]+:[0-9]+$ && "$point" == /* && "$rest" == *" - "* ]] || return 1
        printf -v point '%b' "$point"
        if [[ "$point/" == "$dir/"* ]]; then
            printf '目录内存在挂载点 %q' "$point"
            return 1
        fi

        # Docker 的网络命名空间等 nsfs 挂载以 net:[编号] 表示根，并非文件路径。
        # 先核实挂载点与目标无关，才能跳过这类记录的源路径比较。
        if [[ "$root" != /* ]]; then
            if [[ "${rest#* - }" == "nsfs "* && "$root" =~ ^(net|mnt|ipc|pid|uts|user|cgroup|time):\[[0-9]+\]$ ]] &&
                ! paths_overlap "$dir" "$point"; then
                continue
            fi
            printf '无法识别挂载记录 %s 的根路径' "$id"
            return 1
        fi
        printf -v root '%b' "$root"
        roots["$dev/$id"]="$root"
        if [[ "$dir/" == "${point%/}/"* && ${#point} -gt ${#base} ]]; then
            base="$point"
            filesystem="$dev/$id"
            source="${root%/}${dir#"${point%/}"}"
        fi
    done <<< "$info"
    [[ -n "$base" ]] || return 1
    for key in "${!roots[@]}"; do
        [[ "$key" != "$filesystem" && "${key%/*}" == "${filesystem%/*}" ]] || continue
        if paths_overlap "$source" "${roots[$key]}"; then
            printf '与其他挂载的源路径重叠 %q' "${roots[$key]}"
            return 1
        fi
    done
    return 0
}

# 仅在实际移除默认叶目录后返回成功。进入目录后重新核实身份，find 不跟随链接。
clean_bind_dir() {
    local dir="$1" expected="$2" identity="$3" others="$4"
    if [[ -z "$identity" || "$dir" != "$expected" || ! -d "$dir" || -L "$dir" ||
          "$(realpath -e -- "$dir")" != "$dir" || "$(bind_dir_id "$dir")" != "$identity" ]]; then
        printf '  跳过清理（无法确认是本实例新建的原目录）: %s\n' "$dir"
        return 1
    fi
    if ! bind_path_exclusive "$dir" "$others"; then
        printf '  跳过清理（目录共享、路径重叠或无法核实独占性）: %s\n' "$dir"
        return 1
    fi
    (
        cd -P -- "$dir" || exit 2
        [[ "$(pwd -P)" == "$dir" && "$(bind_dir_id .)" == "$identity" ]] || exit 2
        local reason
        if ! reason=$(bind_path_unmounted "$dir"); then
            printf '  跳过清理（%s）: %s\n' "${reason:-无法核实挂载表}" "$dir"
            exit 3
        fi
        find -P . -xdev -depth -mindepth 1 -delete || exit 1
    )
    case $? in
        0) ;;
        2) printf '  跳过清理（无法进入目录或目录身份发生变化）: %s\n' "$dir"; return 1 ;;
        3) return 1 ;;
        *) printf '  清理失败，目录内容可能只删除了一部分: %s\n' "$dir"; return 1 ;;
    esac
    if [[ "$(realpath -e -- "$dir")" == "$dir" && "$(bind_dir_id "$dir")" == "$identity" ]] && rmdir -- "$dir"; then
        printf '  已删除本地目录: %s\n' "$dir"
    else
        printf '  目录内容已清理，未能移除目录: %s\n' "$dir"
        return 1
    fi
}

# 只尝试移除本实例这一层空目录。不能递归，也不能向上清理 instances/。
remove_empty_bind_root() {
    local dir="$1" identity="$2" others="$3" reason
    if [[ -z "$identity" || ! -d "$dir" || -L "$dir" || "$(realpath -e -- "$dir")" != "$dir" ||
          "$(bind_dir_id "$dir")" != "$identity" ]] || ! bind_path_exclusive "$dir" "$others"; then
        printf '  保留实例根目录（无法确认目录身份或独占性）: %s\n' "$dir"
    elif ! reason=$(bind_path_unmounted "$dir"); then
        printf '  保留实例根目录（%s）: %s\n' "${reason:-无法核实挂载表}" "$dir"
    elif rmdir -- "$dir" 2>/dev/null; then
        printf '  已删除空的实例根目录: %s\n' "$dir"
    else
        printf '  保留实例根目录（目录非空或无法移除）: %s\n' "$dir"
    fi
}

# 删除实例
remove_instance() {
    require_docker || return
    print_section "删除服务实例"

    local target
    target=$(select_instance "选择要删除的实例") || return
    local GAME_PORT MANAGER_PORT ADMIN_PASSWORD RCON_PASSWORD TICK VAC
    local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
    local BIND_DATA_ID BIND_PLUGINS_ID BIND_MANAGER_ID
    load_instance_config "${INSTANCE_DIR}/${target}.conf"

    local labels=(游戏 插件 面板) leaves=(game plugins manager) suffixes=(data plugins manager-data)
    local dirs=() identities=() i j cleanup=false
    local volume_prefix="${PROJECT_NAME}_${target}"
    if [[ "$BIND_MOUNT" == true && -n "$BIND_DATA_DIR$BIND_PLUGINS_DIR$BIND_MANAGER_DIR" ]]; then
        dirs=("$BIND_DATA_DIR" "$BIND_PLUGINS_DIR" "$BIND_MANAGER_DIR")
        identities=("$BIND_DATA_ID" "$BIND_PLUGINS_ID" "$BIND_MANAGER_ID")
    fi

    echo ""
    print_warn "即将删除实例 [${target}] 的容器、实例配置和 Docker 卷。普通卷内的数据将无法恢复！"
    if (( ${#dirs[@]} )); then
        print_info "以下为绑定的宿主机目录，默认保留本地目录及其内容："
        for i in "${!dirs[@]}"; do
            [[ -n "${dirs[i]}" ]] && printf '  %s目录: %s\n' "${labels[i]}" "${dirs[i]}"
        done
        [[ -n "$BIND_MANAGER_DIR" ]] || print_warn "面板数据使用普通卷，将随卷删除。"
    fi

    if ! confirm "确认删除实例 [${target}]" "n"; then
        print_warn "已取消"
        return
    fi

    if (( ${#dirs[@]} )); then
        print_warn "仅可清理本脚本新建且能确认独占的默认目录，删除目录及其内容不可恢复。"
        print_info "三个子目录全部删除后，若默认实例根目录为空，也会一并移除。"
        if confirm "同时删除列出的本地目录？" "n"; then
            cleanup=true
        fi
    fi

    cd "$BASE_DIR" || fatal_error "无法进入部署目录：${BASE_DIR}"

    # 允许重试未完成的删除，也能处理从未启动成功的实例。查询失败不等于资源不存在。
    local containers volumes resource targets=() volume_names=()
    if ! containers=$(docker ps -a --format '{{.Names}}') || ! volumes=$(docker volume ls --format '{{.Name}}'); then
        print_error "无法核实容器和数据卷，已停止删除。"
        return 1
    fi
    for resource in "$target" "${target}-manager"; do
        if [[ $'\n'"$containers"$'\n' == *$'\n'"$resource"$'\n'* ]]; then
            targets+=("$resource")
        fi
    done
    for resource in "${suffixes[@]}"; do
        if [[ $'\n'"$volumes"$'\n' == *$'\n'"${volume_prefix}-$resource"$'\n'* ]]; then
            volume_names+=("${volume_prefix}-$resource")
        fi
    done
    if (( ${#targets[@]} != 2 || ${#volume_names[@]} != 3 )); then
        print_warn "部分资源已不存在，只删除剩余资源和配置，保留本地目录。"
        cleanup=false
    fi

    # 释放卷之前核对真实挂载源。无法确认使用本机 Docker 时保留全部目录。
    if [[ "$cleanup" == true ]]; then
        local endpoint device
        endpoint=$(docker context inspect --format '{{.Endpoints.docker.Host}}') || endpoint=""
        if [[ "$endpoint" != unix:///* || "${DOCKER_HOST:-$endpoint}" != "$endpoint" ]]; then
            print_warn "无法确认使用本机 Docker，跳过本地目录清理。"
            cleanup=false
        else
            for i in "${!dirs[@]}"; do
                [[ -n "${identities[i]}" && -n "${dirs[i]}" ]] || continue
                device=$(docker volume inspect --format '{{if eq .Driver "local"}}{{with .Options}}{{if and (eq .type "none") (eq .o "bind")}}{{.device}}{{end}}{{end}}{{end}}' \
                    "${volume_prefix}-${suffixes[i]}") || device=""
                [[ "$device" == "${dirs[i]}" ]] || identities[i]=""
            done
        fi
    fi

    if (( ${#targets[@]} )); then
        print_info "正在停止并删除容器..."
        if ! docker stop "${targets[@]}" || ! docker rm -f "${targets[@]}"; then
            print_error "容器释放失败，已停止删除，保留实例配置和本地目录。"
            return 1
        fi
    fi

    print_info "正在删除数据卷..."
    for resource in "${volume_names[@]}"; do
        if ! docker volume rm "$resource"; then
            print_error "数据卷 ${resource} 删除失败，保留实例配置和全部本地目录。"
            return 1
        fi
    done

    rm -f "${INSTANCE_DIR}/${target}.conf" || fatal_error "删除实例配置失败，已保留本地目录。"
    generate_compose
    local link="${BASE_DIR}/left4dead2"
    [[ "$target" == l4d2 ]] || link="${BASE_DIR}/left4dead2-${target#l4d2-}"
    if [[ -L "$link" ]]; then
        rm -f "$link" || print_warn "未能移除实例软链接。"
    fi
    print_success "实例 [${target}] 已删除（容器、配置及 Docker 卷）"

    if [[ "$cleanup" == true ]]; then
        local other_paths others default_root="$BASE_DIR/instances/$target" root_id="" removed=0
        if ! other_paths=$(other_bind_paths); then
            print_warn "无法核实其他实例、卷或容器的占用情况，已保留全部本地目录。"
            return
        fi
        if [[ "${dirs[0]}" == "$default_root/game" && -d "$default_root" && ! -L "$default_root" ]]; then
            root_id=$(bind_dir_id "$default_root") || root_id=""
        fi
        for i in "${!dirs[@]}"; do
            [[ -n "${dirs[i]}" ]] || continue
            others="$other_paths"
            for j in "${!dirs[@]}"; do
                [[ "$i" == "$j" ]] || others+=$'\n'"${dirs[j]}"
            done
            if clean_bind_dir "${dirs[i]}" "$default_root/${leaves[i]}" "${identities[i]}" "$others"; then
                ((removed+=1))
            fi
        done
        if (( removed == 3 )); then
            remove_empty_bind_root "$default_root" "$root_id" "$other_paths"
        fi
    elif (( ${#dirs[@]} )); then
        print_info "已保留全部绑定的本地目录。"
    fi
}

# 显示所有实例状态
show_instances() {
    local instances
    instances=$(list_instance_names)

    if [[ -z "$instances" ]]; then
        print_warn "当前没有任何服务实例"
        return
    fi

    print_section "服务实例列表"
    echo ""

    local i=1
    for name in $instances; do
        local GAME_PORT MANAGER_PORT ADMIN_PASSWORD RCON_PASSWORD TICK VAC
        local BIND_MOUNT BIND_DATA_DIR BIND_PLUGINS_DIR BIND_MANAGER_DIR
        local BIND_DATA_ID BIND_PLUGINS_ID BIND_MANAGER_ID
        load_instance_config "${INSTANCE_DIR}/${name}.conf"

        # 容器状态
        local game_status manager_status
        game_status=$(docker inspect -f '{{.State.Status}}' "$name" 2>/dev/null || echo "未创建")
        manager_status=$(docker inspect -f '{{.State.Status}}' "${name}-manager" 2>/dev/null || echo "未创建")

        local game_color="${RED}" manager_color="${RED}"
        [[ "$game_status" == "running" ]] && game_color="${GREEN}"
        [[ "$manager_status" == "running" ]] && manager_color="${GREEN}"

        echo -e "  ${BOLD}${CYAN}[${i}] ${name}${NC}"
        echo -e "      游戏服务器: ${game_color}${game_status}${NC}    端口: ${GAME_PORT}"
        echo -e "      管理面板:   ${manager_color}${manager_status}${NC}    端口: ${MANAGER_PORT}"
        echo -e "      Tick: ${TICK}  |  VAC: ${VAC}"
        echo ""
        ((i++))
    done
}

# ═══════════════════════════════════════════
#  服务控制函数 (启动/停止/重启)
# ═══════════════════════════════════════════

restart_instance() {
    require_docker || return

    if [[ ! -f "$COMPOSE_FILE" ]]; then
        print_error "未找到 docker-compose.yaml，请先添加服务实例"
        return
    fi

    print_section "重启服务实例"

    local target
    target=$(select_instance "选择要重启的实例") || return

    cd "$BASE_DIR" || fatal_error "无法进入部署目录：${BASE_DIR}"
    print_info "正在重启 [${target}]..."
    docker compose restart "${target}" "${target}-manager" || fatal_error "重启失败，请检查上方 Docker Compose 原始错误。"

    echo ""
    print_success "[${target}] 重启完成"
}

# ═══════════════════════════════════════════
#  菜单函数
# ═══════════════════════════════════════════

menu_docker() {
    while true; do
        clear
        print_banner
        print_section "Docker 环境管理"
        echo ""

        if check_docker; then
            echo -e "  状态: ${GREEN}● 已安装${NC}"
            local ver
            ver=$(docker --version 2>/dev/null | sed 's/Docker version //' || echo "未知")
            echo -e "  版本: ${ver}"
        else
            echo -e "  状态: ${RED}● 未安装${NC}"
        fi
        echo ""

        print_menu_item "1" "查看 Docker 详细信息"
        print_menu_item "2" "安装 Docker"
        echo ""
        print_menu_item "0" "返回主菜单"
        echo ""

        local choice
        choice=$(read_input "请选择" "0") || exit 1

        case "$choice" in
            1) show_docker_status; press_enter ;;
            2) install_docker; press_enter ;;
            0) return ;;
            *) print_error "无效选择"; press_enter ;;
        esac
    done
}

menu_images() {
    while true; do
        clear
        print_banner
        print_section "镜像管理"
        echo ""

        load_mirror
        if [[ -n "$MIRROR_URL" ]]; then
            echo -e "  加速源: ${GREEN}${MIRROR_URL}${NC}"
        else
            echo -e "  加速源: ${DIM}未设置 (Docker Hub 官方源)${NC}"
        fi
        echo ""

        print_menu_item "1" "拉取/更新游戏服务器镜像" "${IMAGE_GAME}"
        print_menu_item "2" "拉取/更新管理面板镜像" "${IMAGE_MANAGER}"
        print_menu_item "3" "拉取/更新全部镜像"
        print_menu_item "4" "设置镜像加速源"
        print_menu_item "5" "查看本地镜像信息"
        print_menu_item "6" "重建所有实例 (应用镜像更新)"
        echo ""
        print_menu_item "0" "返回主菜单"
        echo ""

        local choice
        choice=$(read_input "请选择" "0") || exit 1

        case "$choice" in
            1)
                require_docker && pull_image "$IMAGE_GAME" "游戏服务器"
                press_enter ;;
            2)
                require_docker && pull_image "$IMAGE_MANAGER" "管理面板"
                press_enter ;;
            3)
                if require_docker; then
                    pull_image "$IMAGE_GAME" "游戏服务器"
                    pull_image "$IMAGE_MANAGER" "管理面板"
                fi
                press_enter ;;
            4)
                echo ""
                local new_mirror
                new_mirror=$(read_input "输入加速源地址 (留空清除当前设置)" "") || exit 1
                MIRROR_URL="$new_mirror"
                save_mirror
                if [[ -n "$MIRROR_URL" ]]; then
                    print_success "加速源已设置为: ${MIRROR_URL}"
                else
                    print_success "加速源已清除"
                fi
                # 迁移已有镜像标签到新 registry
                if require_docker; then
                    migrate_image_tags
                fi
                # 更新 compose 文件中的镜像地址
                if [[ "$(count_instances)" -gt 0 ]]; then
                    echo ""
                    if confirm "是否同步更新 docker-compose.yaml 中的镜像地址" "y"; then
                        generate_compose
                    fi
                fi
                press_enter ;;
            5)
                if require_docker; then
                    echo ""
                    show_image_info "$IMAGE_GAME" "游戏服务器"
                    echo ""
                    show_image_info "$IMAGE_MANAGER" "管理面板"
                fi
                press_enter ;;
            6)
                if require_docker; then
                    if [[ "$(count_instances)" -eq 0 ]]; then
                        print_warn "当前没有任何服务实例"
                    else
                        cd "$BASE_DIR" || fatal_error "无法进入部署目录：${BASE_DIR}"
                        print_info "正在重建所有实例..."
                        echo ""
                        if docker compose up -d; then
                            echo ""
                            print_success "所有实例已重建并启动"
                            echo ""
                            prune_dangling_images
                        else
                            echo ""
                            fatal_error "重建失败，请检查上方 Docker Compose 原始错误。"
                        fi
                    fi
                fi
                press_enter ;;
            0) return ;;
            *) print_error "无效选择"; press_enter ;;
        esac
    done
}

menu_instances() {
    while true; do
        clear
        print_banner
        print_section "服务实例管理"
        echo ""

        local count
        count=$(count_instances)
        echo -e "  当前实例数: ${BOLD}${count}${NC}"
        echo ""

        print_menu_item "1" "添加新服务实例"
        print_menu_item "2" "修改服务实例配置"
        print_menu_item "3" "删除服务实例"
        print_menu_item "4" "查看所有实例状态"
        print_menu_item "5" "重启指定实例"
        echo ""
        print_menu_item "0" "返回主菜单"
        echo ""

        local choice
        choice=$(read_input "请选择" "0") || exit 1

        case "$choice" in
            1) add_instance; press_enter ;;
            2) edit_instance; press_enter ;;
            3) remove_instance; press_enter ;;
            4) show_instances; press_enter ;;
            5) restart_instance; press_enter ;;
            0) return ;;
            *) print_error "无效选择"; press_enter ;;
        esac
    done
}

# ═══════════════════════════════════════════
#  主菜单
# ═══════════════════════════════════════════

main() {
    require_root

    # 初始化
    ensure_dirs
    try_import_existing

    while true; do
        clear
        print_banner

        # 快速状态概览
        if check_docker; then
            local ver
            ver=$(docker --version 2>/dev/null | sed 's/Docker version /v/' | cut -d, -f1 || echo "")
            echo -e "  Docker: ${GREEN}● 已安装${NC} ${DIM}${ver}${NC}    实例: ${BOLD}$(count_instances)${NC}"
        else
            echo -e "  Docker: ${RED}● 未安装${NC}"
        fi

        load_mirror
        if [[ -n "$MIRROR_URL" ]]; then
            echo -e "  加速源: ${GREEN}${MIRROR_URL}${NC}"
        fi
        echo ""

        print_menu_item "1" "Docker 环境管理"     "安装/查看 Docker"
        print_menu_item "2" "镜像管理"             "拉取/更新/加速源"
        print_menu_item "3" "服务实例管理"         "添加/删除/启停"
        print_menu_item "4" "查看运行状态"         "总览"
        if [[ "$(count_instances)" -eq 0 ]]; then
            echo ""
            print_menu_item "9" "一键安装启动"     "快速部署首个服务器"
        else
            echo ""
            print_menu_item "8" "一键更新所有面板" "拉取/部署/清理"
        fi
        echo ""
        print_menu_item "0" "退出"
        echo ""

        local choice
        choice=$(read_input "请选择" "0") || exit 1

        case "$choice" in
            1) menu_docker ;;
            2) menu_images ;;
            3) menu_instances ;;
            4)
                if check_docker; then
                    show_instances
                else
                    print_error "Docker 未安装"
                fi
                press_enter ;;
            8)
                if [[ "$(count_instances)" -gt 0 ]]; then
                    update_all_managers && return 0
                else
                    print_error "无效选择"
                fi
                press_enter ;;
            9)
                if [[ "$(count_instances)" -eq 0 ]]; then
                    quick_setup
                else
                    print_error "无效选择"; press_enter
                fi ;;
            0)
                exit 0 ;;
            *) print_error "无效选择"; press_enter ;;
        esac
    done
}

main "$@"
