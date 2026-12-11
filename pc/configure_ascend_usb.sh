#!/usr/bin/env bash
set -euo pipefail

connection_name="${ASCEND_USB_CONNECTION:-Ascend USB0}"
usb_interface="${ASCEND_USB_IF:-usb0}"
lan_interface="${ASCEND_LAN_IF:-wlp2s0}"
pc_address="${ASCEND_PC_ADDRESS:-192.168.0.1/24}"
ascend_address="${ASCEND_ADDRESS:-192.168.0.2}"
detector_port="${ASCEND_DETECTOR_PORT:-8090}"

if [[ ${EUID} -ne 0 ]]; then
    echo "请使用 sudo 运行: sudo $0" >&2
    exit 1
fi

if nmcli -t -f NAME connection show | grep -Fxq "${connection_name}"; then
    nmcli connection modify "${connection_name}" \
        connection.interface-name "${usb_interface}" \
        ipv4.method manual \
        ipv4.addresses "${pc_address}" \
        ipv6.method disabled \
        connection.autoconnect yes
else
    nmcli connection add \
        type ethernet \
        ifname "${usb_interface}" \
        con-name "${connection_name}" \
        ipv4.method manual \
        ipv4.addresses "${pc_address}" \
        ipv6.method disabled \
        connection.autoconnect yes
fi

nmcli connection up "${connection_name}"

sysctl -w net.ipv4.ip_forward=1
iptables -C FORWARD -i "${lan_interface}" -o "${usb_interface}" \
    -p tcp --dport "${detector_port}" -j ACCEPT 2>/dev/null ||
    iptables -A FORWARD -i "${lan_interface}" -o "${usb_interface}" \
        -p tcp --dport "${detector_port}" -j ACCEPT
iptables -C FORWARD -i "${usb_interface}" -o "${lan_interface}" \
    -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT 2>/dev/null ||
    iptables -A FORWARD -i "${usb_interface}" -o "${lan_interface}" \
        -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
iptables -t nat -C PREROUTING -i "${lan_interface}" \
    -p tcp --dport "${detector_port}" -j DNAT \
    --to-destination "${ascend_address}:${detector_port}" 2>/dev/null ||
    iptables -t nat -A PREROUTING -i "${lan_interface}" \
        -p tcp --dport "${detector_port}" -j DNAT \
        --to-destination "${ascend_address}:${detector_port}"
iptables -t nat -C POSTROUTING -o "${usb_interface}" -j MASQUERADE 2>/dev/null ||
    iptables -t nat -A POSTROUTING -o "${usb_interface}" -j MASQUERADE

ip -brief -4 address show "${usb_interface}"
ping -c 3 -W 1 "${ascend_address}"
