#!/bin/bash
set -e

K1_HOST=${1:-"spacemit-k1"}
PLUGIN_DIR="/root/.cosmos-star/extensions/sidecar/blackhole-nas"

echo "🚀 开始交叉编译 Blackhole NAS Sidecar 插件 (Linux RISC-V 64)..."
CGO_ENABLED=0 GOOS=linux GOARCH=riscv64 go build -o bin/blackhole-plugin-riscv64 ./cmd/cosmos-star-plugin

echo "📦 传输插件文件至 SpacemiT K1 开发板 ($K1_HOST)..."
ssh root@"$K1_HOST" "mkdir -p $PLUGIN_DIR /var/nas_share"
scp bin/blackhole-plugin-riscv64 root@"$K1_HOST":"$PLUGIN_DIR/blackhole-plugin.new"
scp cmd/cosmos-star-plugin/manifest.json root@"$K1_HOST":"$PLUGIN_DIR/manifest.json"
ssh root@"$K1_HOST" "mv -f $PLUGIN_DIR/blackhole-plugin.new $PLUGIN_DIR/blackhole-plugin && chmod +x $PLUGIN_DIR/blackhole-plugin"

echo "✅ 插件已部署至 $K1_HOST:$PLUGIN_DIR。请通过 cosmos-cli plugin restart rw.qtopie.cosmos.blackhole 启动或重载。"
