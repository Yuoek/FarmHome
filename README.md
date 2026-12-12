# FarmHome · exp

FarmHome 是一个面向农棚场景的 Go Web 控制台，负责实时画面、环境传感、用户会话、告警追溯以及 CPU / NPU / GPU 推理节点转发。

当前 `exp` 分支用于展示课程实验版功能：网页可以对 Exp 训练模型执行 CPU 推理、筛选动物目标、切换模型、检测人物，并使用本地主人特征完成家人识别与自动问好。

> [!IMPORTANT]
> 本分支不包含训练报告、数据集、测试截图、复验结果或模型权重。运行时请通过环境变量提供模型文件路径。`main` 分支继续作为常规发布分支。

## 实验版功能

- 三份实验动物权重切换：`yolo26Exp.pt`、`yolo8Exp.pt`、`yolo5Exp.pt`。
- 检测对象筛选：全部动物、chicken、duck、pig、cow、horse、person。
- 选择动物目标后，服务端仅返回对应类别。
- 人物检测使用独立 `person_yolov8n.pt`，不与动物类别混用。
- 家人识别使用独立开关，不受动物检测对象影响。
- 家人命中后绘制绿色人脸框并标记“家人”，同时通过浏览器 SpeechSynthesis 问好。
- 家人框在下一帧不匹配时立即移除；1.5 秒无成功结果自动过期。
- 支持多张主人照片特征、特征状态查询和清空。
- 优先使用 InsightFace；无可用 ONNX Runtime 时回退到 OpenCV 正面人脸检测与 HOG 特征。
- Go 网站继续提供登录、同源保护、告警截图、多端会话和多语言页面。

## 目录结构

```text
.
├── cmd/farmhome/                 # Go 程序入口
├── internal/farmhome/            # HTTP、鉴权、视频、推理转发、内嵌 Web 资源
├── pc/
│   ├── cpu_inference_server.py   # 实验版 CPU 推理与家人识别节点
│   ├── start-cpu-inference.sh
│   ├── requirements-cpu-inference.txt
│   ├── requirements-owner.txt
│   └── test_cpu_inference_server.py
├── data/                         # 版本、动态与传感器示例
├── deploy/                       # Caddy 与 Anubis 配置
└── go.mod
```

模型文件、主人特征、运行账号、告警记录和截图均被 `.gitignore` 排除。

## 模型文件

仓库不提交权重。建议将模型放在：

```text
~/.local/share/farmhome/models/
├── yolo26Exp.pt
├── yolo8Exp.pt
├── yolo5Exp.pt
└── person_yolov8n.pt
```

也可以自定义目录：

```bash
export YOLO_MODEL_DIR=/path/to/models
export PERSON_MODEL_PATH=/path/to/person_yolov8n.pt
```

- 三份 `*Exp.pt` 是课程实验训练的动物模型，类别为 chicken、duck、pig、cow、horse。
- `person_yolov8n.pt` 是人物检测模型，仅用于 `target=person`。
- 默认动物模型为 YOLOv8n；可通过 `YOLO_MODEL_ID=yolo26|yolo8|yolo5` 修改。
- 默认输入尺寸为 640，可通过 `YOLO_INPUT_SIZE` 修改。

## 快速开始

### 1. 安装 CPU 推理依赖

```bash
python3 -m venv .venv
source .venv/bin/activate
python3 -m pip install -r pc/requirements-cpu-inference.txt
```

如需优先使用 InsightFace：

```bash
python3 -m pip install -r pc/requirements-owner.txt
```

### 2. 启动 CPU 推理节点

```bash
export YOLO_MODEL_DIR="$HOME/.local/share/farmhome/models"
pc/start-cpu-inference.sh
```

默认监听 `127.0.0.1:8090`。启动脚本会检查三份动物权重和人物权重是否齐全；缺失时直接列出缺失路径。

### 3. 启动 Go 网站

另开终端：

```bash
export CPU_INFERENCE_URL=http://127.0.0.1:8090
export CAMERA_PASSWORD='replace-with-a-strong-password'
go run ./cmd/farmhome
```

打开 `http://127.0.0.1:8091/`。

本地调试可临时关闭 Anubis：

```bash
ANUBIS_ENABLED=false go run ./cmd/farmhome
```

> 默认密码为 `Yuoek123`。对外部署前必须通过 `CAMERA_PASSWORD` 更换。

## 使用流程

1. 登录网站并进入“监控画面”。
2. 在推理节点中选择 CPU。
3. 在“检测对象”中选择全部动物、单个动物类别或人。
4. 在“实验模型”中选择 YOLO26n、YOLOv8n 或 YOLOv5n。
5. 如需家人识别，打开独立开关，填写主人名称并上传正面照片。
6. 画面出现已登记主人时，系统绘制绿色“家人”框并自动问好。

主人特征默认保存到：

```text
~/.local/share/farmhome/owners/owners.json
```

也可通过 `OWNER_STATE_DIR` 修改。该文件只包含人脸特征或兼容模式描述子，不保存原始照片。

## CPU 节点协议

状态接口：

```http
GET /api/inference
```

模型选择：

```http
GET  /api/models
POST /api/models/{model_id}
```

动物目标筛选：

```http
POST /api/detect?confidence=0.40&model=yolo8&target=horse
Content-Type: image/jpeg
```

人物检测：

```http
POST /api/detect?confidence=0.40&target=person
Content-Type: image/jpeg
```

家人照片与快速识别：

```http
GET    /api/owners
POST   /api/owners?name=主人
DELETE /api/owners
POST   /api/owners/match
```

`/api/owners/frame` 和 `/api/owners/match` 使用图片原始请求体；Go 网站对外统一通过登录鉴权后的 `/api/inference/owners/{engine}` 代理。

检测响应中的边界框均归一化到 `0..1`。家人匹配响应包含：

```json
{
  "matched": true,
  "name": "主人",
  "similarity": 0.78,
  "threshold": 0.62,
  "backend": "opencv_face",
  "box": [0.12, 0.18, 0.48, 0.72],
  "message": "主人，您好，欢迎回来！"
}
```

## Go 服务接口

| 方法 | 路径 | 鉴权 | 说明 |
|---|---|---:|---|
| `GET` | `/healthz` | 否 | 服务健康检查 |
| `GET` | `/api/version` | 否 | 当前版本和更新内容 |
| `GET` | `/api/news` | 否 | 农棚动态 |
| `GET` | `/api/site-runtime` | 否 | 网站累计运行时间 |
| `GET` | `/api/sensors` | 是 | 环境传感指标与趋势 |
| `GET/POST` | `/api/cameras` | 是 | 列出或添加视频源 |
| `POST` | `/api/cameras/discover` | 是 | 扫描局域网视频源 |
| `GET/PUT` | `/api/inference/nodes/{engine}` | 是 | 查询或配置推理节点 |
| `POST` | `/api/inference/detect/{engine}` | 是 | 转发 JPEG 并返回检测结果 |
| `GET/POST/DELETE` | `/api/inference/owners/{engine}` | 是 | 查询、上传或清空主人特征 |
| `POST` | `/api/inference/owners/{engine}/match` | 是 | 独立快速家人识别 |

## 常用环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `CAMERA_LISTEN_ADDR` | `0.0.0.0:8091` | Go 网站监听地址 |
| `CAMERA_BACKEND_URL` | `http://localhost:8090` | 默认代理后端 |
| `CAMERA_USERNAME` | `Yuoek` | 默认管理员账号 |
| `CAMERA_PASSWORD` | `Yuoek123` | 默认密码，生产必须覆盖 |
| `CPU_INFERENCE_URL` | 空 | CPU 推理节点 URL |
| `NPU_INFERENCE_URL` | 空 | NPU 推理节点 URL |
| `GPU_INFERENCE_URL` | 空 | GPU 推理节点 URL |
| `YOLO_MODEL_DIR` | `~/.local/share/farmhome/models` | 实验模型目录 |
| `YOLO_MODEL_ID` | `yolo8` | 默认动物模型 |
| `YOLO_INPUT_SIZE` | `640` | 模型输入尺寸 |
| `PERSON_MODEL_PATH` | 模型目录下的人物权重 | 人物检测模型 |
| `OWNER_STATE_DIR` | `~/.local/share/farmhome/owners` | 主人特征目录 |
| `OWNER_BACKEND` | `auto` | `auto`、`insightface`、`opencv_face` 或 `orb` |
| `OWNER_MATCH_THRESHOLD` | 按后端自动 | 家人匹配阈值 |
| `FARMHOME_STATE_DIR` | `var` | Go 运行状态目录 |
| `ANUBIS_ENABLED` | `true` | 是否启用 Anubis 浏览器验证 |

## 测试

```bash
go test ./...
go vet ./...
python3 -m unittest discover -s pc -p 'test_*.py' -v
```

测试只验证代码和交互协议，不包含训练报告、模型权重、数据集、截图或复验结果。

## 安全建议

1. 不要将 `pc/models/`、`OWNER_STATE_DIR`、`var/` 或 `.env` 提交到 Git。
2. 推理节点默认只绑定回环地址，由 Go 服务统一代理。
3. 对外站点必须启用 HTTPS、Anubis 和强密码。
4. 主人照片只在本机提取特征；如使用 InsightFace，请确认依赖来源和模型许可。
5. 定期备份 `var/`，但不要将备份上传到公开仓库。

## 已知边界

- 实验分支不包含训练和评测材料；仓库只保存可运行代码。
- 环境数据为演示数据，SQLite 写入闭环仍可继续完善。
- 真实 RTSP 断网恢复、长时间运行和功耗需要在目标现场验证。
- 当前无 InsightFace 的环境会使用 OpenCV 正面人脸回退；生产使用前应使用多组真实照片评估误识率和拒识率。
