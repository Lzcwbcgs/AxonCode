#!/usr/bin/env bash
# axoncode one-click installer
#
# Usage:
#   Default repository: Lzcwbcgs/AxonCode
#   bash scripts/install.sh [--version vX.Y.Z] [--prefix ~/.local] [--from-source]
#
# 默认:从 GitHub Releases 拉取最新预编译二进制到 ~/.local/bin/axoncode,并把 ~/.local/bin
# 加入 shell PATH。
#
# --from-source 走 go build(需本机 Go 1.26+),适合开发者。

set -euo pipefail

# ---------------------------------------------------------------------------
# 配置:仓库 + 下载来源。
#   SOURCE=github(默认)/ gitee —— 国内用户用 gitee 加速:
#     curl -fsSL <install.sh> | SOURCE=gitee bash
#   OWNER/REPO 可用 AXONCODE_OWNER/AXONCODE_REPO 覆盖(两边仓库名不同的话)。
# ---------------------------------------------------------------------------
OWNER="${AXONCODE_OWNER:-Lzcwbcgs}"
REPO="${AXONCODE_REPO:-AxonCode}"
BIN_NAME="axoncode"

SOURCE="${SOURCE:-${AXONCODE_SOURCE:-github}}"
case "$SOURCE" in
    github)
        GIT_HOST="github.com"
        RELEASE_API="https://api.github.com/repos/${OWNER}/${REPO}/releases/latest"
        DL_BASE="https://github.com/${OWNER}/${REPO}/releases/download"
        RELEASE_PAGE="https://github.com/${OWNER}/${REPO}/releases"
        ;;
    gitee)
        # Gitee 兼容 GitHub 的 release 下载 URL 格式;版本查询走 Gitee v5 OpenAPI。
        GIT_HOST="gitee.com"
        RELEASE_API="https://gitee.com/api/v5/repos/${OWNER}/${REPO}/releases/latest"
        DL_BASE="https://gitee.com/${OWNER}/${REPO}/releases/download"
        RELEASE_PAGE="https://gitee.com/${OWNER}/${REPO}/releases"
        ;;
    *)
        echo "Unknown SOURCE: $SOURCE (用 github 或 gitee)" >&2
        exit 1
        ;;
esac

# ---------------------------------------------------------------------------
# 颜色 & 日志
# ---------------------------------------------------------------------------
if [ -t 1 ]; then
    RED='\033[0;31m'
    GREEN='\033[0;32m'
    YELLOW='\033[1;33m'
    BLUE='\033[0;34m'
    CYAN='\033[0;36m'
    BOLD='\033[1m'
    RESET='\033[0m'
else
    RED='' GREEN='' YELLOW='' BLUE='' CYAN='' BOLD='' RESET=''
fi

info()    { echo -e "${CYAN}[INFO]${RESET}  $*"; }
success() { echo -e "${GREEN}[OK]${RESET}    $*"; }
warn()    { echo -e "${YELLOW}[WARN]${RESET}  $*"; }
error()   { echo -e "${RED}[ERROR]${RESET} $*" >&2; }
step()    { echo -e "\n${BOLD}${BLUE}==>${RESET}${BOLD} $*${RESET}"; }

# ---------------------------------------------------------------------------
# 参数
# ---------------------------------------------------------------------------
VERSION=""
PREFIX=""
FROM_SOURCE=false

while [ $# -gt 0 ]; do
    case "$1" in
        --version) VERSION="$2"; shift 2 ;;
        --prefix)  PREFIX="$2";  shift 2 ;;
        --from-source) FROM_SOURCE=true; shift ;;
        --help|-h)
            cat <<EOF
axoncode 一键安装

用法:
  $0                          安装最新版到 ~/.local/bin
  $0 --version v0.1.0         指定版本
  $0 --prefix /usr/local      改安装前缀(默认 ~/.local,二进制最终在 \$PREFIX/bin)
  $0 --from-source            本地 go build(需 Go 1.26+),适合 fork/开发者

环境变量:
  AXONCODE_VERSION=v0.1.0        等同于 --version
  AXONCODE_PREFIX=/opt/axoncode     等同于 --prefix
EOF
            exit 0
            ;;
        *) error "Unknown argument: $1"; exit 1 ;;
    esac
done

if [ -z "$OWNER" ]; then
    error "Set AXONCODE_OWNER to the account that hosts AxonCode."
    exit 1
fi

# env 兜底(curl | bash 场景下没法传参,只能用 env)
VERSION="${VERSION:-${AXONCODE_VERSION:-}}"
PREFIX="${PREFIX:-${AXONCODE_PREFIX:-$HOME/.local}}"
BIN_DIR="$PREFIX/bin"

# ---------------------------------------------------------------------------
# Banner
# ---------------------------------------------------------------------------
echo ""
echo -e "${BOLD}${CYAN}  ┌─────────────────┐${RESET}"
echo -e "${BOLD}${CYAN}  │     axoncode       │${RESET}   终端里的 AI 代码助手"
echo -e "${BOLD}${CYAN}  └─────────────────┘${RESET}   ${GIT_HOST}/${OWNER}/${REPO}"
echo ""

# ---------------------------------------------------------------------------
# Step 1: 检测平台
# ---------------------------------------------------------------------------
step "Detecting platform"

OS=""
case "$(uname -s)" in
    Darwin) OS="darwin" ;;
    Linux)  OS="linux"  ;;
    MINGW*|MSYS*|CYGWIN*) OS="windows" ;;
    *) error "Unsupported OS: $(uname -s)"; exit 1 ;;
esac

ARCH=""
case "$(uname -m)" in
    x86_64|amd64) ARCH="amd64" ;;
    arm64|aarch64) ARCH="arm64" ;;
    *) error "Unsupported arch: $(uname -m)"; exit 1 ;;
esac



success "Platform: ${OS}/${ARCH}"

# ---------------------------------------------------------------------------
# Step 1.5: Alpine / musl 兼容层
# 预编译 linux 二进制是 glibc 动态链接 —— OCR 经 purego 在运行时 dlopen,链接器据此产出
# 动态可执行(即便 CGO_ENABLED=0 也非纯静态)。Alpine 用 musl,缺 glibc 解释器
# /lib64/ld-linux-*.so → 装好也跑不起来(见 issue #99)。装 gcompat + libc6-compat
# 提供 glibc 兼容层即可正常运行(已实测)。
# ---------------------------------------------------------------------------
if [ "$OS" = "linux" ] && { [ -f /etc/alpine-release ] || ldd --version 2>&1 | grep -qi musl; }; then
    warn "检测到 musl libc(Alpine 等):axoncode 预编译二进制为 glibc 动态链接,需 glibc 兼容层才能运行。"
    info "请先用系统包管理器安装兼容层，例如 Alpine 的 gcompat。"
fi

# ---------------------------------------------------------------------------
# Step 2: 检测必备工具
# ---------------------------------------------------------------------------
step "Checking required tools"

need() {
    if ! command -v "$1" &>/dev/null; then
        error "需要 \`$1\`,请先安装。"
        case "$OS" in
            darwin) info "macOS: brew install $1" ;;
            linux)  info "Linux: sudo apt install -y $1   # 或对应包管理器" ;;
        esac
        exit 1
    fi
}
need curl
need tar

install_binary() {
    mkdir -p "$BIN_DIR"
    local staged
    staged=$(mktemp "$BIN_DIR/.axoncode.XXXXXXXX")
    if ! install -m 0755 "$1" "$staged" || ! "$staged" --version; then
        rm -f "$staged"
        exit 1
    fi
    mv -f "$staged" "$BIN_DIR/$BIN_NAME"
    success "Installed: $BIN_DIR/$BIN_NAME"
}

if [ "$FROM_SOURCE" = true ]; then
    need git
    need go
    GO_VER=$(go version | awk '{print $3}' | sed 's/^go//')
    info "Found Go ${GO_VER}"
fi

# ---------------------------------------------------------------------------
# Step 3: 从源码安装(可选分支)
# ---------------------------------------------------------------------------
if [ "$FROM_SOURCE" = true ]; then
    step "Building from source"
    TMPDIR=$(mktemp -d)
    trap 'rm -rf "$TMPDIR"' EXIT
    info "Cloning ${OWNER}/${REPO} into $TMPDIR..."
    git clone --depth=1 "https://${GIT_HOST}/${OWNER}/${REPO}.git" "$TMPDIR/${REPO}"
    info "Running go build..."
    BUILTIN_VER=$(date +%Y%m%d%H%M%S)  # 注入内嵌 skill 版本号,触发安装后自动刷新
    (cd "$TMPDIR/${REPO}" && go build -trimpath -ldflags="-s -w -X axoncode/skill.builtinVersion=${BUILTIN_VER}" -o "$BIN_NAME" .)
    install_binary "$TMPDIR/${REPO}/${BIN_NAME}"
else
    # ---------------------------------------------------------------------------
    # Step 3b: 解析版本(--version 优先,否则查 latest)
    # ---------------------------------------------------------------------------
    step "Resolving version"
    if [ -z "$VERSION" ]; then
        info "Querying latest release from ${SOURCE}..."
        # 先写到临时文件再解析,避免 curl | grep 管道断写导致 (23) 错误
        VERSION_FILE=$(mktemp)
        if curl -fsSL --connect-timeout 10 --max-time 15 \
            -H "Accept: application/json" "$RELEASE_API" -o "$VERSION_FILE"; then
            VERSION=$(sed -nE 's/.*"tag_name":[[:space:]]*"([^"]+)".*/\1/p' "$VERSION_FILE" | sed -n '1p')
        fi
        rm -f "$VERSION_FILE"
        if [ -z "$VERSION" ] && [ "$SOURCE" = github ]; then
            info "Checking GitHub release redirect..."
            effective=$(curl -fsSIL --max-time 15 -o /dev/null -w '%{url_effective}' "$RELEASE_PAGE/latest") || effective=""
            if [[ "$effective" == "$RELEASE_PAGE/tag/"* ]]; then
                VERSION=${effective#"$RELEASE_PAGE/tag/"}
            fi
        fi
        if [ -z "$VERSION" ]; then
            error "无法解析最新版本。请用 --version v0.1.0 显式指定。"
            exit 1
        fi
    fi
    [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]] || { error "Invalid tag: $VERSION"; exit 1; }
    success "Version: ${VERSION}"

    # ---------------------------------------------------------------------------
    # Step 4: 下载 + 解压
    # ---------------------------------------------------------------------------
    step "Downloading release asset"

    # goreleaser v2 的 {{.Version}} 不含 v 前缀,产物名 e.g. axoncode_0.1.0_darwin_arm64.tar.gz
    # URL 路径里的 tag 仍保留 v 前缀。
    # 注意:asset 前缀来自 goreleaser 的 project_name(axoncode),不是 GitHub 仓库名(AxonCode)。
    VERSION_NO_V="${VERSION#v}"
    EXT="tar.gz"
    [ "$OS" = "windows" ] && EXT="zip"
    ASSET="${BIN_NAME}_${VERSION_NO_V}_${OS}_${ARCH}.${EXT}"
    URL="${DL_BASE}/${VERSION}/${ASSET}"

    TMPDIR=$(mktemp -d)
    trap 'rm -rf "$TMPDIR"' EXIT
    info "URL: ${URL}"
    # --progress-bar:下载大文件时显示进度条(去掉 -s 的静默,保留 -S 让出错仍报错)
    if ! curl -fSL --progress-bar --connect-timeout 10 --max-time 120 "$URL" -o "$TMPDIR/$ASSET"; then
        error "下载失败。常见原因:版本号不存在,或该平台没出包。"
        info "可在浏览器查看可用资产:${RELEASE_PAGE}/tag/${VERSION}"
        exit 1
    fi
    success "Downloaded: $(du -h "$TMPDIR/$ASSET" | awk '{print $1}')"

    curl -fsSL "$DL_BASE/$VERSION/checksums.txt" -o "$TMPDIR/checksums.txt"
    EXPECTED=$(awk -v name="$ASSET" 'NF == 2 && ($2 == name || $2 == "*" name) {print $1}' "$TMPDIR/checksums.txt")
    if command -v sha256sum >/dev/null; then
        ACTUAL=$(sha256sum < "$TMPDIR/$ASSET" | awk '{print $1}')
    else
        need shasum
        ACTUAL=$(shasum -a 256 < "$TMPDIR/$ASSET" | awk '{print $1}')
    fi
    if ! [[ "$EXPECTED" =~ ^[a-f0-9]{64}$ ]] || [ "$ACTUAL" != "$EXPECTED" ]; then
        error "Missing, duplicate or incorrect SHA256 for $ASSET"
        exit 1
    fi
    success "Checksum OK"

    info "Extracting..."
    if [ "$EXT" = "tar.gz" ]; then
        tar -xzf "$TMPDIR/$ASSET" -C "$TMPDIR"
    else
        need unzip
        unzip -q "$TMPDIR/$ASSET" -d "$TMPDIR"
    fi

    # 找解压出的二进制(goreleaser 的 archive 把二进制放在根)
    BIN_SRC="$TMPDIR/$BIN_NAME"
    [ "$OS" = "windows" ] && BIN_SRC="$TMPDIR/${BIN_NAME}.exe"
    if [ -z "$BIN_SRC" ] || [ ! -f "$BIN_SRC" ]; then
        error "解压后未找到 ${BIN_NAME} 可执行文件"
        exit 1
    fi

    # ---------------------------------------------------------------------------
    # Step 5: 安装到目标目录
    # ---------------------------------------------------------------------------
    step "Installing to ${BIN_DIR}"

    install_binary "$BIN_SRC"
fi

# ---------------------------------------------------------------------------
# Step 5.5: 记录安装来源
# `axoncode upgrade` / 应用内升级检查据此决定回 GitHub 还是 Gitee(查版本 API + 重跑哪个源的脚本)。
# 用独立的纯文本标记文件,免去在 shell 里合并 meta.json(没 jq 也能 echo 一行)。
# ---------------------------------------------------------------------------
printf '1\n' > "$BIN_DIR/$BIN_NAME.managed"
mkdir -p "$HOME/.axoncode"
printf '%s\n' "$SOURCE" > "$HOME/.axoncode/.upgrade_source"

# ---------------------------------------------------------------------------
# Step 6: PATH 配置 (改 shell rc)
# ---------------------------------------------------------------------------
step "Setting up shell PATH"

# 已经在 PATH 里就跳
if [[ ":$PATH:" == *":$BIN_DIR:"* ]]; then
    success "${BIN_DIR} 已在 PATH"
else
    # 选 rc 文件。两步走:
    #   (1) append_rc:往所有【已存在】的 rc 追加一份,belt-and-suspenders(用户常多 shell 混用)。
    #   (2) ensure_rc:按当前 $SHELL 保证【交互式 shell 必读】的那个 rc 存在且含 PATH(缺则创建)。
    # 为什么需要 (2):旧逻辑"文件不存在就跳过"会让"只有 .zprofile、没 .zshrc"的 Mac(Homebrew
    # 引导只建 .zprofile)一个 rc 都写不到 → axoncode 装了却不在 PATH。而且 .zprofile 只在登录 shell 读,
    # tmux / 子 shell / 手敲 zsh 这类非登录交互只读 .zshrc —— 所以落点必须是覆盖全交互场景的 .zshrc。
    printf -v quoted_dir '%q' "$BIN_DIR"
    LINE="export PATH=$quoted_dir:\$PATH"
    append_rc() {
        local rc="$1"
        # 注意:必须 return 0。裸 return 会带回上一条命令([ -f ])的退出码,
        # 文件不存在时即 1,在 set -e 下会让整个安装在第一个不存在的 rc 处中止。
        [ -f "$rc" ] || return 0
        if grep -Fq "$LINE" "$rc"; then
            info "PATH 已在 $(basename "$rc") 配过"
            return 0
        fi
        printf "\n# axoncode\n%s\n" "$LINE" >> "$rc"
        success "已加入 $(basename "$rc")"
    }
    # 缺则创建:保证这个 rc 一定拿到 PATH。
    ensure_rc() {
        local rc="$1"
        if [ -f "$rc" ] && grep -Fq "$LINE" "$rc"; then
            info "PATH 已在 $(basename "$rc") 配过"
            return 0
        fi
        printf "\n# axoncode\n%s\n" "$LINE" >> "$rc"
        success "已写入 $(basename "$rc")"
    }
    append_rc "$HOME/.zshrc"
    append_rc "$HOME/.zprofile"
    append_rc "$HOME/.bashrc"
    append_rc "$HOME/.bash_profile"
    # Linux 桌面环境(sddm/gdm/lightdm)通常走 .profile 而非 .bashrc
    append_rc "$HOME/.profile"

    # 按当前 shell 保底:确保"交互式 shell 必读的 rc"存在(缺则建)。
    #   zsh  → .zshrc:登录+非登录交互都读,覆盖 Terminal/iTerm/tmux/子shell/VSCode(默认登录)
    #   bash → .bash_profile(mac 登录 shell 读)+ .bashrc(非登录交互读),两个都要
    #   fish → 交给下面的 config.fish 专段(语法不同)
    case "$(basename "${SHELL:-sh}")" in
        zsh)  ensure_rc "$HOME/.zshrc" ;;
        bash)
            if [ ! -f "$HOME/.bash_profile" ] && [ ! -f "$HOME/.profile" ] && [ ! -f "$HOME/.bash_login" ]; then
                ensure_rc "$HOME/.bash_profile"
            fi
            append_rc "$HOME/.bash_login"
            ensure_rc "$HOME/.bashrc"
            ;;
        fish) : ;;
        *)    ensure_rc "$HOME/.profile" ;;
    esac

    # fish:不同语法。$SHELL 是 fish 时缺文件也要建(同 zsh/bash 的保底);否则仅在已存在时追加。
    FISH_CFG="$HOME/.config/fish/config.fish"
    if [ "$(basename "${SHELL:-sh}")" = fish ] || [ -f "$FISH_CFG" ]; then
        mkdir -p "$(dirname "$FISH_CFG")"
        if [ -f "$FISH_CFG" ] && grep -Fq "$quoted_dir" "$FISH_CFG"; then
            info "PATH 已在 config.fish 配过"
        else
            printf "\n# axoncode\nfish_add_path %s\n" "$quoted_dir" >> "$FISH_CFG"
            success "已加入 config.fish"
        fi
    fi
fi

# 使当前 shell 立即可用(不等 source)
export PATH="$BIN_DIR:$PATH"

# ---------------------------------------------------------------------------
# Step 7: 验证
# ---------------------------------------------------------------------------
step "Verifying"

if [ -x "$BIN_DIR/$BIN_NAME" ]; then
    success "$("$BIN_DIR/$BIN_NAME" --version)"
else
    error "$BIN_DIR/$BIN_NAME 不可执行"
    exit 1
fi

# ---------------------------------------------------------------------------
# Done
# ---------------------------------------------------------------------------
echo ""
echo -e "${BOLD}${GREEN}axoncode 安装完成!${RESET}"
echo ""
echo "  下一步:"
echo "    ⚠ 当前 shell 还没拿到新 PATH(子进程改不了父进程环境)。任选其一让它生效:"
echo "         exec \$SHELL                # 推荐:换个新 shell 替代当前"
echo "         source ~/.bashrc           # 或:bash 用户重读 rc"
echo "         source ~/.zshrc            # 或:zsh 用户重读 rc(登录 shell 也可 source ~/.zprofile)"
echo "         source ~/.config/fish/config.fish   # 或:fish"
echo ""
echo "    新开的 terminal 自动生效,不用做任何事。"
echo ""
echo "    首次启动会引导你配置 API key(写入 ~/.axoncode/model.yaml)"
echo ""
echo "  卸载请运行 axoncode uninstall"
echo ""
