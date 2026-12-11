<p align="center">
  <img src="./internal/farmhome/static/farm-guardian-mark.png" width="148" alt="FarmHome 洛洛家标志">
</p>

<h1 align="center">FarmHome <sub>洛洛家</sub></h1>

<p align="center">
  <strong>农棚智能守望台</strong><br>
  把实时画面、跨网段接入、CPU / NPU / GPU 推理、环境传感与告警追溯放进同一套 Web 控制台。
</p>

<p align="center">
  <a href="https://go.dev/">
    <img alt="Go 1.22" src="https://img.shields.io/badge/Go-1.22-00ADD8?style=flat-square&logo=go&logoColor=white">
  </a>
  <img alt="Version 1.0.0" src="https://img.shields.io/badge/version-1.0.0-6f8f5b?style=flat-square">
  <img alt="Web Console" src="https://img.shields.io/badge/Web-console-3b6f5b?style=flat-square">
  <img alt="Camera and ROS" src="https://img.shields.io/badge/video-Camera%20%7C%20ROS-4f7a52?style=flat-square">
  <img alt="CPU NPU GPU" src="https://img.shields.io/badge/inference-CPU%20%7C%20NPU%20%7C%20GPU-d99e43?style=flat-square">
  <a href="./deploy/anubis/README.md">
    <img alt="Protected by Anubis" src="https://img.shields.io/badge/guard-Anubis%20v1.28.2-1f6feb?style=flat-square">
  </a>
  <a href="https://farmhome.yuoek.icu">
    <img alt="Live site" src="https://img.shields.io/badge/live-farmhome.yuoek.icu-2ea043?style=flat-square&logo=googlechrome&logoColor=white">
  </a>
</p>

<p align="center">
  <a href="#功能">功能</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#架构">架构</a> ·
  <a href="#配置">配置</a> ·
  <a href="#部署">部署</a> ·
  <a href="#开发">开发</a>
</p>

FarmHome 是一个面向农棚场景的 Go 服务。它为浏览器和 FarmHome Android 客户端提供统一的视频源、
推理节点、用户会话、告警记录与环境数据接口；视频来源和推理引擎彼此独立，可以组合使用本机摄像头、
IP 摄像头、ROS 图像话题以及远端 CPU、NPU、GPU 节点。

当前发布版本为 **1.0.0**，正式站点为 **[farmhome.yuoek.icu](https://farmhome.yuoek.icu)**。

## 功能

- 🎥 **多源视频**：支持手机摄像头 JPEG 帧、IP 摄像头 MJPEG 和 PC ROS `sensor_msgs/Image`。
- 🧠 **推理引擎解耦**：每路视频独立选择 CPU、NPU 或 GPU；切换视频源不会绑定或接管推理节点。
- 🌐 **跨网段中转**：Go 服务统一代理不同 IPv4 网段中的视频源与推理节点，不要求所有设备处于同一广播域。
- 🔎 **局域网发现**：自动扫描同网段 IP 摄像头、ROS 视频桥与推理服务，也支持 ROS 话题查询和切换。
- 📈 **环境感知**：读取 CSV 指标，提供温度、湿度、气体和光照等数据的轮询历史、统计与趋势图。
- 🚨 **告警追溯**：保留完整告警历史，并将每条事件的现场截图写入本地状态目录。
- 🔐 **访问保护**：账号登录与会话管理之外，默认串联 Techaro Anubis Proof-of-Work，公开入口不会绕过验证。
- 📱 **响应式控制台**：Web 页面支持中文 / English、明暗主题，并与 Android 客户端共用后端协议。
- 📦 **易部署**：Web 静态资源通过 `embed` 打入可执行文件，状态与内容使用独立目录持久化。

## 预览

<p align="center">
  <img src="./internal/farmhome/static/farm-guardian-hero.png" width="860" alt="FarmHome 巴哥守望员主视觉">
</p>

<p align="center">
  <sub>洛洛家守望员：让复杂的连接与识别留在幕后，把画面和告警留在眼前。</sub>
</p>

## 快速开始

### 前置要求

- Go **1.22+**
- Techaro Anubis **v1.28.2**；仓库提供固定版本和 SHA-256 校验的安装脚本
- 可选：Python 3、Flask、OpenCV 与 Ultralytics，用于运行示例 CPU YOLO 节点

### 启动服务

在仓库根目录执行：

```sh
./deploy/anubis/install-native.sh
export CAMERA_PASSWORD='replace-with-a-strong-password'
go run ./cmd/farmhome
```

打开 <http://127.0.0.1:8091/>。首次请求会先进入 Anubis 验证页，验证完成后再显示 FarmHome 登录页。
默认本地账号为 `Yuoek`；设置 `CAMERA_PASSWORD` 后使用新密码登录。

仅做离线调试时，可以临时关闭 Anubis：

```sh
ANUBIS_ENABLED=false go run ./cmd/farmhome
```

> [!WARNING]
> `ANUBIS_ENABLED=false` 会绕过首页验证，只应在可信的本地调试环境使用。首次部署的默认密码为
> `Yuoek123`，对外提供服务前必须通过 `CAMERA_PASSWORD` 修改。

### 构建与测试

```sh
go test ./...
go build -trimpath -ldflags="-s -w" -o farmguard ./cmd/farmhome
```

生成的 `farmguard` 包含 Web 控制台静态资源；运行时仍需保留 `data/`，并按需准备 `deploy/` 和
`pc/` 中的配置或辅助脚本。

## 架构

```text
Browser / FarmHome Android
            │
            │ HTTPS
            ▼
        Caddy :443
            │
            ▼
    FarmHome Go :8091
    ├── /healthz、站点图标等按策略放行
    └── Anubis :8923
              │
              ▼
    FarmHome core :18091
    ├── 登录、设备、告警、传感与版本接口
    ├── IP 摄像头 / ROS 视频桥代理
    └── CPU / NPU / GPU 推理节点代理
```

默认只对外暴露 Go 的 `8091` 端口，应用内核监听 `127.0.0.1:18091`。浏览器必须经过 Anubis；
`FarmHome-Android` 请求、`/healthz` 与站点图标根据 `deploy/anubis/botPolicies.yaml` 的规则处理。

## 视频与推理

| 视频来源 | 接入方式 | 说明 |
| --- | --- | --- |
| 手机摄像头 | Camera2 输出 JPEG 帧 | 可在 Android 端使用内置 TFLite CPU 推理 |
| IP 摄像头 | `/info.json`、`/video/mjpeg` | 同网段可由客户端直连，跨网段由 Go 中转 |
| PC ROS | 视频桥 `/api/ros/topics`、`/raw` | 选择单个发布者的 `sensor_msgs/Image` 话题 |

推理节点只接收当前画面的 JPEG 帧，不读取、绑定或接管摄像头 URL。因此切换视频源不会影响节点配置，
切换推理引擎也不会中断视频播放。App 与节点同网段时优先直连；跨网段或直连失败时，通过 Go 的
`/api/inference/detect/{engine}` 转发。

启动仓库自带的 CPU YOLO 节点：

```sh
YOLO_MODEL_PATH=/path/to/yolov8n.pt pc/start-cpu-inference.sh
```

节点默认监听 `127.0.0.1:8090`，由登录后的 FarmHome 服务代理，不应直接暴露到公网。

## 节点协议

远端推理节点至少提供以下接口：

```http
GET /api/inference
Accept: application/json
```

返回值应声明节点类型和可用状态：

```json
{
  "engine": "npu",
  "backend": "Ascend NPU",
  "available": true
}
```

检测请求使用 JPEG 原始请求体：

```http
POST /api/detect?confidence=0.40
Content-Type: image/jpeg
```

返回值包含归一化到 `0..1` 的检测框、置信度和类别：

```json
{
  "engine": "npu",
  "inference_ms": 18.4,
  "detections": [
    {
      "class_id": 0,
      "label": "person",
      "confidence": 0.92,
      "left": 0.31,
      "top": 0.18,
      "right": 0.67,
      "bottom": 0.89
    }
  ]
}
```

`pc/rosYolo_0_5.py` 和 `pc/cpu_inference_server.py` 都实现了这套协议。也可以直接通过环境变量预置节点：

```sh
CPU_INFERENCE_URL=http://cpu-worker:8090
NPU_INFERENCE_URL=http://192.168.0.2:8090
GPU_INFERENCE_URL=http://gpu-host:8090
go run ./cmd/farmhome
```

登录后还可通过 `PUT /api/inference/nodes/cpu`、`PUT /api/inference/nodes/npu`、
`PUT /api/inference/nodes/gpu` 更新节点配置。

## 配置

常用环境变量：

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `CAMERA_LISTEN_ADDR` | `0.0.0.0:8091` | FarmHome 对外监听地址 |
| `CAMERA_BACKEND_URL` | `http://localhost:8090` | 视频 / 检测代理的默认后端地址 |
| `CAMERA_USERNAME` | `Yuoek` | 默认管理员用户名 |
| `CAMERA_PASSWORD` | 首次运行密码 `Yuoek123` | 默认管理员密码；生产环境必须覆盖 |
| `FARMHOME_STATE_DIR` | `var` | 摄像头、用户、告警和运行状态目录 |
| `FARMHOME_SENSOR_FILE` | `data/sensor_result.csv` | 环境传感 CSV |
| `FARMHOME_SENSOR_SIMULATED` | `true` | 是否生成滚动模拟读数 |
| `FARMHOME_HUGO_API_BASE_URL` | `https://yuoek.icu` | 版本与农棚动态 API 基础地址 |
| `FARMHOME_VERSION_FILE` | `data/version.md` | API 不可用时的版本回退文件 |
| `FARMHOME_NEWS_FILE` | `data/news.md` | API 不可用时的动态回退文件 |
| `FARMHOME_RUNTIME_FILE` | `var/site_runtime.json` | 网站累计运行起点 |
| `ANUBIS_ENABLED` | `true` | 是否启用浏览器入口验证 |
| `ANUBIS_BIN` | 自动查找 | 指定 Anubis 可执行文件 |
| `ANUBIS_URL` | 自动启动本地实例 | 使用外部 Anubis 实例 |
| `ANUBIS_COOKIE_SECURE` | 本地为 `false` | HTTPS 部署时应设为 `true` |
| `ANUBIS_TRUST_PROXY_HEADERS` | `false` | 可信反向代理后读取真实客户端 IP |

摄像头、推理节点、用户、告警和运行计时默认写入 `var/`：

```text
var/
├── camera_devices.json
├── inference_nodes.json
├── users.json
├── site_runtime.json
├── browser_alerts.json
└── browser_alert_snaps/
```

可以通过 `CAMERA_DEVICES_FILE`、`INFERENCE_NODES_FILE`、`CAMERA_USERS_FILE` 和
`FARMHOME_RUNTIME_FILE` 单独覆盖路径。`var/` 已加入 `.gitignore`，其中可能包含设备凭据、
用户信息和现场截图，部署后应限制目录权限并做好备份。

## 数据与内容

环境接口 `GET /api/sensors` 需要登录。服务读取 CSV 的指标列与单位，并保留最近一段时间的滚动历史；
接真实传感器时可关闭模拟数据：

```sh
FARMHOME_SENSOR_FILE=/path/to/sensor_result.csv \
FARMHOME_SENSOR_SIMULATED=false \
go run ./cmd/farmhome
```

版本与农棚动态优先读取 Hugo API，失败时回退到本地 Markdown：

```md
{{< version code="1" name="1.0.0" >}}
本次更新内容
{{< /version >}}
```

```md
{{< news title="实时预览标题" subtitle="监控画面标题" subnews="监控画面消息" >}}
农棚动态内容
{{< /news >}}
```

浏览器优先访问 `https://yuoek.icu/api/farmhome/version/` 和
`https://yuoek.icu/api/farmhome/news/`；直连失败时，再使用 FarmHome 的 `/api/version`、
`/api/news` 及本地回退文件。

## 部署

生产环境推荐使用 Caddy 终止 TLS，再转发到 FarmHome：

```text
Internet -> Caddy :443 -> FarmHome Go :8091 -> Anubis -> FarmHome core :18091
```

仓库中的 [deploy/Caddyfile](./deploy/Caddyfile) 可直接作为 `https://farmhome.yuoek.icu` 的入口配置。
生产环境至少设置：

```dotenv
CAMERA_PASSWORD=<strong-password>
ANUBIS_COOKIE_SECURE=true
ANUBIS_TRUST_PROXY_HEADERS=true
ANUBIS_REDIRECT_DOMAINS=https://farmhome.yuoek.icu
ED25519_PRIVATE_KEY_HEX=<openssl rand -hex 32>
```

多实例部署必须共享同一 Anubis 签名密钥和持久化验证存储。完整的 Anubis 安装、外部实例模式、
Caddy 配置与机器人策略见 [deploy/anubis/README.md](./deploy/anubis/README.md)。

健康检查无需登录：

```sh
curl -fsS http://127.0.0.1:8091/healthz
```

## 主要接口

| 方法 | 路径 | 鉴权 | 说明 |
| --- | --- | --- | --- |
| `GET` | `/healthz` | 否 | 服务健康检查 |
| `GET` | `/api/version` | 否 | 当前版本和更新内容 |
| `GET` | `/api/news` | 否 | 农棚动态 |
| `GET` | `/api/site-runtime` | 否 | 网站累计运行时间 |
| `GET` | `/api/sensors` | 是 | 环境传感指标与趋势 |
| `GET/POST` | `/api/cameras` | 是 | 列出或添加视频源 |
| `POST` | `/api/cameras/discover` | 是 | 扫描局域网视频源 |
| `GET/PUT` | `/api/inference/nodes/{engine}` | 是 | 查询或配置推理节点 |
| `POST` | `/api/inference/detect/{engine}` | 是 | 转发 JPEG 并返回检测结果 |

页面入口为 `/login`、`/`、`/monitor` 和 `/devices`。Android 客户端与 Web 控制台共用视频、
推理和用户接口，但 Go 服务与 Android 工程可以独立构建、部署和升级。

## 开发

```sh
# 运行全部单元测试
go test ./...

# 静态检查
go vet ./...

# 在具备真实局域网的机器上启用摄像头扫描测试
FARMHOME_LIVE_DISCOVERY=1 \
go test ./internal/farmhome -run TestLiveCameraDiscovery -v
```

项目结构：

```text
.
├── cmd/farmhome/       # Go 可执行程序入口
├── internal/farmhome/  # HTTP、认证、视频、推理、传感与内嵌 Web 资源
├── data/               # 版本、农棚动态和传感示例数据
├── deploy/             # Caddy 与 Anubis 部署配置
├── pc/                 # ROS、CPU 推理与 Ascend 辅助脚本
└── var/                # 首次运行后生成的状态目录，不提交 Git
```

## 安全建议

1. 首次部署后立即修改默认密码，或注册独立管理员账号。
2. 对外站点始终启用 HTTPS、Anubis 和可信代理头配置。
3. 限制 `var/` 的读取权限；其中的设备凭据、用户会话与告警截图不应上传到公开仓库。
4. 推理节点和视频桥优先绑定回环地址或可信内网地址，由 FarmHome 统一代理。
5. 定期备份 `var/`，升级前先在副本环境验证数据文件兼容性。

---

<p align="center">
  <sub>
    README 首屏与文档结构参考
    <a href="https://github.com/neovim/neovim">Neovim</a> 与
    <a href="https://github.com/JuanZoran/Trans.nvim">Trans.nvim</a>；
    FarmHome 与上述项目无隶属关系。
  </sub>
</p>
