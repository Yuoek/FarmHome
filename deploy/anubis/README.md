# Techaro Anubis v1.28.2

固定使用官方发布版本：
https://github.com/TecharoHQ/anubis/releases/tag/v1.28.2

默认架构由 Go 主程序自动启动并保护全部浏览器入口：

```text
Browser -> FarmHome Go public :8091 -> Anubis :8923 -> FarmHome Go internal :18091
```

公开 Go 入口只反向代理到 Anubis；FarmHome 处理逻辑只绑定回环地址。访问 `/` 时先
完成 Anubis 验证，验证成功后才会继续到 FarmHome 登录和首页。

## 本地 HTTP

先安装经过 SHA-256 校验的原生二进制，再从仓库根目录启动 Go：

```sh
./deploy/anubis/install-native.sh
go run ./cmd/farmhome
```

打开 http://127.0.0.1:8091/。浏览器首先收到官方 Proof-of-Work 页面，Android
`FarmHome-Android` 请求按策略直接通过。Anubis 指标位于
`http://127.0.0.1:9090/metrics`。

`start-local.sh` 和 `compose.yaml` 仍可用于外部 Anubis 模式。此时 Go 应设置
`ANUBIS_AUTO_START=false` 和 `ANUBIS_URL=http://127.0.0.1:8923`，Anubis 的
`TARGET` 必须是 `http://127.0.0.1:18091`。

本地 HTTP 使用 `ANUBIS_COOKIE_SECURE=false`。Go 会通过
`X-FarmHome-Client-IP` 把真实客户端地址传给 Anubis，避免反向代理后所有用户共享
同一个验证身份。

## HTTPS 生产部署

1. 用 Caddy/Nginx/Cloudflare Tunnel 终止 TLS，并转发到 Go `127.0.0.1:8091`。
2. 将 `X-Real-IP` 设置为真实客户端地址。
3. 为 Go 设置：

```dotenv
ANUBIS_COOKIE_SECURE=true
ANUBIS_TRUST_PROXY_HEADERS=true
ANUBIS_REDIRECT_DOMAINS=https://farmhome.yuoek.icu
ED25519_PRIVATE_KEY_HEX=<openssl rand -hex 32>
```

生产环境应使用持久化验证存储；多实例必须共享相同的签名密钥。可直接使用仓库根目录的
[`deploy/Caddyfile`](../Caddyfile) 作为 `https://farmhome.yuoek.icu` 的 Caddy 入口配置，
并将 [`.env.production.example`](./.env.production.example) 复制为不会提交到 Git 的
`.env.production` 后填入持久化 `ED25519_PRIVATE_KEY_HEX`。

## 当前机器人策略

- 明确拒绝 GPTBot、ClaudeBot 等命名的 AI 抓取器。
- 浏览器和普通自动化客户端进入 Anubis Proof-of-Work。
- 放行 `FarmHome-Android`、健康检查、well-known 路由和图标。
- 启用 naive honeypot 与 Anubis 生成的 robots.txt。

站点例外请修改 [botPolicies.yaml](./botPolicies.yaml)。`ANUBIS_ENABLED=false` 会
显式绕过验证；默认配置不会在 Anubis 不可用时静默开放首页。
