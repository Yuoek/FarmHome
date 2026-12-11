# FarmHome Go Service

发布版本：`1.0.0`。

正式部署域名：`https://farmhome.yuoek.icu`。

本目录是可独立构建、部署和上传 GitHub 的 Go 项目。版本、农棚动态和传感示例默认读取 `data/`，也可通过环境变量指向外部 Hugo 内容目录。


## Techaro Anubis 首页验证（v1.28.2）

Go 现在自动启动并串联 Techaro Anubis。浏览器访问 FarmHome 首页时，请求链路为：

```text
Browser -> FarmHome Go :8091 -> Anubis :8923 -> FarmHome 内部 Go :18091
```

对外只暴露 `8091`，应用后端只监听 `127.0.0.1:18091`。因此直接访问首页会先显示
Anubis Proof-of-Work 验证页，验证成功并写入 Cookie 后才会进入 FarmHome 登录流程。
Android 的 `FarmHome-Android` 请求、`/healthz` 和站点图标按策略直接放行。

首次本地启动需要下载固定版本、校验 SHA-256 的官方 Anubis 二进制：

```sh
./deploy/anubis/install-native.sh
go run .
```

然后打开 `http://127.0.0.1:8091/`。如果已有 Anubis 二进制，也可以设置
`ANUBIS_BIN=/path/to/anubis`。默认找不到二进制或策略文件时，Go 会拒绝以未验证的
公开站点模式启动。

常用配置：

- `ANUBIS_ENABLED=false`：显式关闭验证，仅用于离线调试。
- `ANUBIS_AUTO_START=false`、`ANUBIS_URL=http://127.0.0.1:8923`：使用外部启动的
  Anubis；外部实例的 `TARGET` 必须指向 `http://127.0.0.1:18091`。
- `ANUBIS_TRUST_PROXY_HEADERS=true`：部署在可信的 Caddy/Nginx 后面时，从
  `X-Real-IP`/`X-Forwarded-For` 获取真实客户端地址。
- `ANUBIS_COOKIE_PARTITIONED=false`：本地 HTTP 默认关闭 CHIPS；Chrome 不允许
  非 HTTPS Cookie 使用 `Partitioned`，否则会误报“浏览器已禁用 Cookie”。

生产环境由 Caddy 或其他 TLS 代理转发到 Go `8091`，并设置：

```dotenv
ANUBIS_COOKIE_SECURE=true
ANUBIS_TRUST_PROXY_HEADERS=true
ANUBIS_REDIRECT_DOMAINS=https://farmhome.yuoek.icu
ED25519_PRIVATE_KEY_HEX=<openssl rand -hex 32>
```

生产 Caddy 入口配置位于 `deploy/Caddyfile`，完整策略、部署脚本和 Compose 示例位于 `deploy/anubis/`。

版本按钮会先使用浏览器缓存立即打开版本与农棚动态，再在后台刷新接口内容，避免菜单点击被网络请求阻塞。

## 视频来源与推理节点

视频来源和推理引擎相互独立：

- 手机摄像头：Camera2 输出 JPEG 帧。
- 手机镜头：可在 App 中选择前置或后置摄像头，选择会保存在当前设备。
- IP 摄像头：App 自动比较摄像头与手机的本机 IPv4 网段。同网段时直接访问
  摄像头 `/info.json` 和 `/video/mjpeg`，不需要 Go 服务；跨网段时才通过 Go。
- ROS 视频：由 PC ROS 节点发布 `sensor_msgs/Image`，App 选择具体话题。

每路视频分别保存 `CPU / NPU / GPU` 选择。App 的 CPU 使用内置 TFLite；
NPU、GPU 使用远端节点。Go 后端也可以登记独立的 CPU 节点，并通过同一个
`/api/inference/detect/{engine}` 中转三类引擎。只有节点在线且报告的类型匹配时
才会计为可用。

添加 ROS 视频时，如果没有手动选择图像话题，App 会自动绑定一个可用且只有单个
发布者的 Image 话题，优先选择 `/farm_camera/image_raw`。选择 NPU/GPU 时，App
只把当前来源取得的 JPEG 帧提交给节点；节点不读取、绑定或接管摄像头 URL，因此
摄像头地址变化、视频来源切换和推理引擎切换互不影响。

登录页提供“同网段 IP 摄像头”入口。同网段设备保存在 App 私有偏好中；即使 Go
离线也可添加、切换、移除和运行手机 CPU YOLO。移动到其他网段后，App 会在 Go
可用时把已保存的跨网段摄像头登记到 Go，由 Go 提供转发和跨网段联通。

在 App 的“推理引擎”卡片中点击“配置 NPU / GPU 推理节点”填写节点地址。
配置保存在 Go 服务的 `inference_nodes.json`，不会提交到 Git。

Go 所在设备需要独立 CPU 节点时，可启动仓库提供的 CPU YOLO 服务：

```sh
YOLO_MODEL_PATH=/path/to/yolov8n.pt pc/start-cpu-inference.sh
curl -X PUT http://127.0.0.1:8091/api/inference/nodes/cpu   -H 'Content-Type: application/json'   -d '{"name":"本机 CPU YOLO","url":"http://127.0.0.1:8090"}'
```

该节点默认只监听 `127.0.0.1:8090`，由认证后的 Go 服务代理，不直接暴露到局域网。
App 内置 TFLite CPU 仍只在 Android 端运行；Web 的 CPU 选项使用上述后端 CPU 节点。

### 手机端布局

手机端主导航固定在顶部，版本、语言和主题通过右上角三横线菜单展开。登录页为底部累计时间预留独立区域，ENTER 按钮位于巴哥图片下方、FarmHome 时间信息上方并水平居中。以上布局已在本地 Firefox 的 `390×844` 和 `360×740` 视口完成实际点击和几何位置验证。

### 手机端布局

手机端主导航直接并入顶部毛玻璃菜单栏；右上角三横线菜单采用 `https://yuoek.icu` 手机 UI 风格：全屏半透明白色磨砂玻璃层、右侧纵向菜单、右上角关闭叉号，并锁定背景滚动。三横线菜单完全采用 Yuoek 手机 UI 的实际参数：亮色背景为 `neutral-100/50`，夜间为 `neutral-900/50`，背景模糊为 Tailwind `backdrop-blur-sm` 对应的 `8px`，并使用全屏右侧纵向菜单和右上角关闭叉号。菜单打开时主页和登录页均模糊正文并隐藏主页主导航，避免顶部栏过滤导致菜单尺寸或背景差异。语言采用“中文 ⇄ EN”单击切换，不使用下拉框。页面卡片、统计项、设备项、设置项、状态提示和操作按钮采用透明平面布局，表单控件使用底边线呈现，统一融入公共页面背景。手机端顶部栏使用低透明度绿灰磨砂玻璃；主导航仅用绿色下划线标记当前页面。其他卡片、表单、菜单项和普通按钮不显示下划线，点击操作也不再产生绿色线或反馈背景。实时总览各区域不使用分隔边框。三横线菜单使用透明绿灰玻璃效果；桌面、平板和手机表单统一使用磨砂透明输入框。手机端登录与注册输入框使用小圆角、透明磨砂背景和细描边；语言切换与提交按钮保持透明。首页手机顶部栏与监控画面、登录设备页共用同一套绿灰毛玻璃背景，不再单独透明；三横线设置层保留自身的 Yuoek 半透明模糊背景。版本弹窗关闭按钮使用独立的 SVG 叉号，避免通用按钮样式覆盖。三横线菜单锚定在顶部栏内部：粘性顶部栏下随栏固定，普通登录页中则和顶部栏一起随页面滚动。菜单文字统一使用同一响应式字号、字体族和行高，不再逐项缩放。浮层固定占据视口右侧 30%%，右边缘贴齐屏幕，取消圆角、边框、阴影和额外遮罩。菜单文字统一使用同一响应式字号、字体族和行高，不再逐项自动缩放；三横线按钮在弹窗打开前后位置保持不变。按钮点击不再生成绿色下划线。手机语言按钮仅在手机端显示，桌面和平板保留原有语言选择控件。背景由固定景深层、多层径向渐变和花园图片构成，滚动状态下保持稳定。夜间模式使用深绿灰玻璃、浅色文字和浅绿下划线。夜间模式统一使用深色渐变、浅色文字和透明组件；菜单、版本弹窗、告警弹窗和设备配置弹窗均为全屏融合层，不使用悬浮矩形面板。

登录页为底部累计时间预留独立区域，ENTER 按钮位于巴哥图片下方、FarmHome 时间信息上方并水平居中。监控画面默认使用 `cover` 填满视频框，移动端采用 4:3 画面比例并压缩画面角标、传感数据和控制文字。以上布局已在本地 Firefox 完成实际点击与几何位置验证。

## 告警日志

实时总览默认显示当前设备最近 8 条告警，点击“查看全部”可打开完整历史弹窗。弹窗加载该设备全部已保存记录，弹窗复用版本弹窗的玻璃模板、头图、标题和关闭按钮，支持滚动、刷新、语言切换，并可直接打开每条告警对应的现场截图。后端不再按固定条数删除告警记录，历史会持续追加到 `browser_alerts.json`，截图保存在 `browser_alert_snaps/`。

## 网站累计运行时间

网站底部计时通过公开接口 `GET /api/site-runtime` 获取服务器持久化的最初启动时间，并持续显示总天数、小时、分钟和秒。首次运行会创建 `site_runtime.json`；全新部署会从第一次启动开始计时，之后刷新页面、跨过午夜或重启 Go 服务都不会重置。

可通过 `FARMHOME_RUNTIME_FILE` 修改状态文件路径，或用 `FARMHOME_SITE_STARTED_AT=2026-12-08T17:21:52+08:00` 显式指定起点。

## 环境传感数据

Web 总览通过认证后的 `GET /api/sensors` 读取 `data/sensor_result.csv` 的指标列与单位，并以当前时间为节点实时生成滚动模拟数据。后端保留最近 40 个节点，每 3 秒新增一个采样，温度、湿度和其他指标会沿时间轴持续变化。

```text
data/sensor_result.csv
```

接口返回最新的温度、湿度、氨气、二氧化碳和光照读数，以及同一时间轴上的滚动历史记录、最小值、最大值、均值和变化量。总览页只保留指标卡和温度时间曲线，不再显示热点图或柱状图；监控画面的右上角使用无背景、等宽字体的 `temp:`、`hum:`、`sim:` 终端式读数。温度高于 25°C 显示红色，低于 10°C 显示白色，其余范围为绿色。

“显示传感数据”开关保存在当前浏览器，并同时控制总览分析区和视频读数浮层。后续增加真实温湿度传感器时，只需让数据源提供相同的数值列与 `create_time`、`ts` 时间字段；可通过 `FARMHOME_SENSOR_FILE` 替换 CSV 路径。默认按模拟数据展示，接入真实数据后可设置：

```sh
FARMHOME_SENSOR_FILE=/path/to/sensor_result.csv FARMHOME_SENSOR_SIMULATED=false go run .
```

## 节点协议

远端节点必须提供：

- `GET /api/inference`：返回 `{"engine":"cpu"}`、`{"engine":"npu"}` 或
  `{"engine":"gpu"}`，并可附带 `available` 与后端名称。
- `POST /api/detect?confidence=0.40`：请求体为 JPEG，返回归一化检测框。

`pc/rosYolo_0_5.py` 已实现该协议，并可用
`INFERENCE_ENGINE=npu|gpu|cpu` 声明节点类型。Go 服务可用以下环境变量预置节点：

```sh
CPU_INFERENCE_URL=http://cpu-worker:8090
NPU_INFERENCE_URL=http://192.168.0.2:8090
GPU_INFERENCE_URL=http://gpu-host:8090
INFERENCE_NODES_FILE=inference_nodes.json
go run .
```

也可以登录后通过 `PUT /api/inference/nodes/cpu`、`PUT /api/inference/nodes/npu`
或 `PUT /api/inference/nodes/gpu` 配置节点。未配置独立 CPU 节点时，Go 的节点列表
仍会返回一项 `builtin=true` 的 App 内置 CPU；此时调用
`POST /api/inference/detect/cpu` 会返回 `409`，避免把手机本地推理误当成后端起算。

ROS 视频由 `pc/ros_video_bridge.py` 在 PC 的 ROS 容器中订阅 Image 话题并输出
原始 MJPEG。推理节点只接收 App 上传的 JPEG，不再读取、绑定或接管视频源：

```sh
docker exec -it humble-cam bash
source /opt/ros/humble/setup.bash
ROS_VIDEO_PORT=8095 python3 /root/ros_ws/ros_video_bridge.py
```

App 需要为 ROS 视频填写 PC 视频桥地址和 `8095` 端口；NPU/GPU 则在“推理引擎”
卡片中独立配置。关闭或切换推理不会停止 ROS 视频。

App 登录页的“同网段 IP / ROS”模式可以直接扫描当前网段：IP 摄像头通过
`4444/info.json` 识别，PC ROS 视频桥通过 `8095/api/ros/topics` 识别。
发现、ROS 话题切换、状态查询和 `/raw` 播放都由手机直连完成，Go 服务停止时仍可使用。

Web 监控画面也提供两处自动扫描：

- 视频源“自动扫描”调用 `POST /api/cameras/discover`，检查当前私有网段的
  `4444` IP 摄像头、`8095` ROS 视频桥，以及 `8080/8081` 检测视频服务。
- 推理节点“自动扫描”调用 `POST /api/inference/discover`，检查 `8090/8080`
  的 `/api/inference` 或 `/api/status`，按节点声明的 `cpu/npu/gpu` 自动接入。
- 监控画面选择 CPU/NPU/GPU 后，浏览器会从当前 MJPEG/ROS 原始画面抽取 JPEG，
  通过 `/api/inference/detect/{engine}` 发送到所选节点，并把检测框和统计叠加回画面。
  未配置后端 CPU 节点时，App 内置 CPU 不能在 Web 中使用。
- 扫描只覆盖本机所在私有 IPv4 网段，最多 254 个地址，并绕过系统 HTTP 代理直连。

## 跨网段中转

Go 是唯一需要同时访问各网段的进程。App 与 Go 之间、Go 与视频源/推理节点之间
都可以处于不同 IPv4 网段；不要求手机、摄像头、ROS 主机和加速器处于同一广播域。

- IP MJPEG：Go 拉取源 `/video/mjpeg`，App 通过 `/api/cameras/{id}/raw` 读取。
- PC ROS：Go 调用视频桥 `/api/ros/topics`、`/api/ros/topic`，再代理 `/raw`。
- 手机本地摄像头：App 输出 JPEG，跨网段推理时把帧提交给 Go 的
  `/api/inference/detect/{engine}`，由 Go 转发给 CPU/NPU/GPU 节点。
- 推理引擎：App 与节点同网段时直连；跨网段或直连探测失败时使用 Go 登记的节点。

Go 默认监听 `0.0.0.0:8091`，所在主机需要具有到所有源和目标节点的路由。App 把
曾经保存的跨网段 IP/ROS 设备同步到 Go 时会保留原始模式、ROS 话题和认证信息，
因此移动网络后不会再把 ROS 视频误登记成普通 MJPEG。

Android App 是独立的 Git 项目，Go 与 Android 构建互不依赖。

## Web 控制台与版本接口

Go 静态控制台与 Android App 共用同一套视频、推理分离逻辑。总览页可直接配置
CPU/NPU/GPU 节点并查看探测状态；添加设备时可选 PC ROS 视频桥，监控页可发现、
刷新并切换 ROS 图像话题。多发布者话题会禁用选择，避免不同摄像头帧交错。

版本信息默认读取 `data/version.md`，正文使用：

```md
{{< version code="1" name="1.0.0" >}}
更新内容
{{< /version >}}
```

农棚动态默认读取 `data/news.md`，正文使用 `news` shortcode。`title`/`news` 用于实时预览，`subtitle`/`subnews` 用于监控画面：

```md
{{< news title="实时预览标题" subtitle="监控画面标题" subnews="监控画面消息" >}}
实时预览消息
{{< /news >}}
```

Go 控制台会直接读取 `data/version.md` 和 `data/news.md`。也可通过 `FARMHOME_VERSION_FILE` 与 `FARMHOME_NEWS_FILE` 指向独立 Hugo 仓库中的同名文件。

需要验证更新弹窗时，把 shortcode 中的 `code`/`name` 临时改成高于已安装 APK 的
版本号，重新启动 App 即可；验证完成后恢复与实际发布版本一致的值。

Go Web 控制台由 `/api/version` 和 `/api/news` 直接读取上述 Markdown 文件，因此只运行
`localhost:8091` 也能显示版本与新闻弹窗。浏览器每 15 秒检查一次内容变化，并保留顶部
`v版本号` 按钮供手动刷新和查看。

