#!/usr/bin/env bash
set -euo pipefail

lan_interface="${LAN_IF:-wlp2s0}"
usb_interface="${ASCEND_USB_IF:-usb0}"
ascend_host="${ASCEND_HOST:-192.168.0.2}"
ascend_port="${ASCEND_HTTP_PORT:-8090}"
lan_port="${ASCEND_PROXY_PORT:-8090}"
camera_host="${CAMERA_HOST:-192.168.1.100}"
camera_port="${CAMERA_PORT:-4444}"
camera_relay_port="${ASCEND_CAMERA_RELAY_PORT:-8092}"

interface_ipv4() {
    ip -4 -o address show dev "$1" |
        awk '$4 ~ /^[0-9.]+/ { split($4, parts, "/"); print parts[1]; exit }'
}

lan_address="${LAN_BIND:-$(interface_ipv4 "${lan_interface}")}"
usb_address="${USB_BIND:-$(interface_ipv4 "${usb_interface}")}"

if [[ -z "${lan_address}" || -z "${usb_address}" ]]; then
    echo "缺少网络地址：${lan_interface}=${lan_address:-未配置} ${usb_interface}=${usb_address:-未配置}" >&2
    echo "请先运行 sudo ./configure_ascend_usb.sh" >&2
    exit 1
fi

for command_name in socat ping; do
    if ! command -v "${command_name}" >/dev/null 2>&1; then
        echo "缺少命令: ${command_name}" >&2
        exit 1
    fi
done

if ! ping -c 1 -W 1 "${ascend_host}" >/dev/null 2>&1; then
    echo "昇腾 ${ascend_host} 不可达，请检查 usb0 和 NetworkManager 连接。" >&2
    exit 1
fi

proxy_pid=""
camera_pid=""

cleanup() {
    [[ -n "${proxy_pid}" ]] && kill "${proxy_pid}" 2>/dev/null || true
    [[ -n "${camera_pid}" ]] && kill "${camera_pid}" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

socat "TCP-LISTEN:${lan_port},bind=${lan_address},fork,reuseaddr" \
    "TCP:${ascend_host}:${ascend_port}" &
proxy_pid=$!

socat "TCP-LISTEN:${camera_relay_port},bind=${usb_address},fork,reuseaddr" \
    "TCP:${camera_host}:${camera_port}" &
camera_pid=$!

sleep 1
if ! kill -0 "${proxy_pid}" 2>/dev/null; then
    echo "NPU 服务端口映射启动失败: ${lan_address}:${lan_port}" >&2
    exit 1
fi
if ! kill -0 "${camera_pid}" 2>/dev/null; then
    echo "摄像头 TCP 中继启动失败: ${usb_address}:${camera_relay_port}" >&2
    exit 1
fi

echo "NPU Go 后端: http://${lan_address}:${lan_port}"
echo "NPU 摄像头源: https://${usb_address}:${camera_relay_port}/video/mjpeg"
echo "保持此终端运行；按 Ctrl+C 停止端口映射。"

wait -n "${proxy_pid}" "${camera_pid}"
