# 部署

LLMIO 是一个单二进制服务。控制台前端已经编译进二进制，启动后同时提供页面、聊天 API 和管理 API。数据保存在本地 SQLite 文件中。

![部署结构](images/deployment.svg)

## 部署方式

| 方式 | 适用场景 |
|---|---|
| Docker Compose | 推荐。升级、挂载卷和环境变量都清晰。 |
| Docker | 单容器运行，参数直接写在命令行。 |
| 发布包 | 不使用 Docker，直接运行 Linux / Windows / macOS 二进制。 |
| 源码构建 | 需要修改代码或使用 `master` 最新提交。 |

## Docker Compose

创建目录：

```bash
mkdir -p llmio && cd llmio
```

创建 `docker-compose.yml`：

```yaml
services:
  llmio:
    image: atopos31/llmio:latest
    container_name: llmio
    ports:
      - "7070:7070"
    volumes:
      - ./db:/app/db
    environment:
      - GIN_MODE=release
      - TOKEN=<TOKEN>
      - TZ=Asia/Shanghai
    restart: unless-stopped
```

启动并检查：

```bash
docker compose up -d
docker compose ps
curl -H "X-LLMIO-Admin-Token: <TOKEN>" http://localhost:7070/api/version
```

升级：

```bash
docker compose pull
docker compose up -d
```

容器重建不会删除 `./db`。升级前建议先停止容器并复制这个目录。

## Docker

```bash
docker run -d \
  --name llmio \
  -p 7070:7070 \
  -v "$(pwd)/db:/app/db" \
  -e GIN_MODE=release \
  -e TOKEN=<TOKEN> \
  -e TZ=Asia/Shanghai \
  --restart unless-stopped \
  atopos31/llmio:latest
```

## 发布包

从 [Releases](https://github.com/atopos31/llmio/releases) 下载对应平台的压缩包。以 Linux amd64 为例：

```bash
wget https://github.com/atopos31/llmio/releases/download/v0.10.3/llmio_0.10.3_linux_amd64.tar.gz
tar -xzf llmio_0.10.3_linux_amd64.tar.gz
GIN_MODE=release TOKEN=<TOKEN> ./llmio
```

程序会在当前目录创建 `./db/llmio.db`。请让运行用户对 `./db` 有读写权限。

## 从源码构建

要求：

- Go 1.26.6 或兼容版本（以 `go.mod` 为准）。
- Node.js 20 与 pnpm（仅构建前端时需要）。

构建前端资源：

```bash
cd webui
pnpm install
pnpm run build
cd ..
```

构建二进制：

```bash
go build -o llmio .
```

或者使用项目提供的目标：

```bash
make webui   # 构建前端
go build -o llmio .
```

启动：

```bash
TOKEN=<TOKEN> GIN_MODE=release ./llmio
```

## 环境变量

| 变量 | 说明 | 默认值 | 备注 |
|---|---|---|---|
| `TOKEN` | 控制台登录与 API 鉴权令牌 | 空 | 公网部署必须设置。为空时管理接口和聊天接口不校验令牌。 |
| `LLMIO_ALLOW_ADMIN_TOKEN_INFERENCE` | 是否允许 `TOKEN` 直接用于推理入口 | `true` | 设为 `false` 后推理入口必须使用 AuthKey；空值或无法解析的值按 `false` 处理并记录 Error 日志。 |
| `LLMIO_TRUSTED_PROXIES` | 可信反向代理的 IP 或 CIDR | `127.0.0.1/32,::1/128` | 逗号分隔；`none` 表示不信任任何代理。远程或容器反向代理必须显式配置。拒绝 `0.0.0.0/0`、`::/0`，非法条目回退回环默认并记录 Error 日志。 |
| `LLMIO_ADMIN_AUTH_FAIL_LIMIT` | `/api` 失败鉴权次数上限 | `10` | `0` 关闭；合法范围 1–1000；非法值回退 `10` 并记录 Error 日志。 |
| `LLMIO_ADMIN_AUTH_FAIL_WINDOW` | `/api` 失败鉴权滑动窗口 | `1m` | 合法范围 1s–24h；非法值回退 `1m` 并记录 Error 日志。 |
| `GIN_MODE` | Gin 运行模式 | `debug` | 生产环境设为 `release`。 |
| `LLMIO_SERVER_PORT` | 服务监听端口 | `7070` | 只改监听端口，不改变容器映射。 |
| `TZ` | 时区 | 宿主机默认 | 影响日志时间、定时清理与峰谷计费的工作日判定。容器中建议显式设置。 |
| `DB_COMPRESS` | 新写入的请求正文是否压缩存储 | `true` | 设为 `false` 只影响新写入的行，历史压缩行仍可读。 |
| `DB_VACUUM` | 启动时执行一次 SQLite `VACUUM` | 不执行 | 设为 `true` 启用。需要独占写入与约 2 倍库大小的空闲磁盘。 |
| `DB_AUTO_VACUUM_REBUILD` | 既有库是否在启动时转换为增量回收模式 | `auto` | `auto` 只对空库设置；`on` 对既有库执行一次 `VACUUM` 完成转换；`off` 不修改。 |
| `LLMIO_QUOTA_CONFIG` | 配额配置文件路径 | `./db/quota.config.json` | 文件内容由控制台读写，不落数据库。 |
| `LLMIO_QUOTA_ALLOW_WRITE` | 是否允许配额写操作 | 允许 | 只有值为 `false`（区分大小写）时进入只读模式。 |
| `LLMIO_DB_PATH` | 数据库文件路径 | `./db/llmio.db` | 用于把数据库放到指定位置。 |
| `PORT` | 平台注入的监听端口 | 空 | 仅在未设置 `LLMIO_SERVER_PORT` 时使用。 |
| `LLMIO_DEMO_SEED` | 启动时灌入演示数据 | 不启用 | 只用于展示环境。会往空库写入演示提供商、模型与日志。 |
| `VERCEL` | Vercel 平台标记 | 空 | 平台自带。会启用演示数据与临时数据库路径。 |

关于压缩与回收的完整操作见[数据库维护](Database-Maintenance)。关于配置接口与策略键见[配置说明](Configuration)。

## 反向代理

LLMIO 自身只监听 HTTP，不处理 TLS。公网部署时在前面放 Nginx、Caddy 或云负载均衡。

Nginx 示例：

```nginx
server {
    listen 443 ssl http2;
    server_name llmio.example.com;

    ssl_certificate     /etc/letsencrypt/live/llmio.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/llmio.example.com/privkey.pem;

    client_max_body_size 100m;

    location / {
        proxy_pass http://127.0.0.1:7070;
        proxy_http_version 1.1;
        # 转发全部请求头（包括 X-LLMIO-Admin-Token 与 Authorization）
        proxy_pass_request_headers on;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;

        # 流式响应必须关闭缓冲
        proxy_buffering off;
        proxy_cache off;

        # 大于模型配置的超时时间
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

要点：

- 关闭 `proxy_buffering`，否则 SSE 会被代理攒起来，客户端看不到逐字输出。
- `proxy_read_timeout` 要大于模型的超时时间。
- 如果客户端会发送大请求体，调大 `client_max_body_size`。
- 不需要 WebSocket 配置。
- 如果使用 Cloudflare 等 CDN，确认其没有缓冲 `text/event-stream`。

Caddy 示例：

```caddy
llmio.example.com {
    reverse_proxy 127.0.0.1:7070 {
        flush_interval -1
        header_up X-Real-IP {remote_host}
    }
}
```

`flush_interval -1` 让 Caddy 立即转发流式响应。Caddy 默认转发请求头（包括 `X-LLMIO-Admin-Token`），也不默认在访问日志中记录请求头。

### 真实客户端地址

反向代理必须把真实客户端地址追加到转发头，LLMIO 才能为访问日志、`ChatLog` 与失败鉴权限流识别同一个客户端：

- Nginx 使用 `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;` 与 `proxy_set_header X-Real-IP $remote_addr;`。`$proxy_add_x_forwarded_for` 会保留已有链并追加直连来源。
- Caddy 的 `reverse_proxy` 默认追加 `X-Forwarded-For`；如需 `X-Real-IP` 可显式设置 `header_up X-Real-IP {remote_host}`。
- 远程或容器反向代理（Docker 网桥、Kubernetes Ingress、另一台主机）不在回环地址上，必须在 `LLMIO_TRUSTED_PROXIES` 中显式配置其 IP 或 CIDR；否则 LLMIO 不信任其转发头，客户端身份会退化为代理地址。
- 直连公网来源不受信：客户端直接发送的 `X-Forwarded-For` 会被忽略。
- 多级代理按信任链从右向左取第一个不受信的地址。
- 不要配置 `0.0.0.0/0` 或 `::/0`，它们会被拒绝并回退回环默认。
- 不要信任未受控的代理地址，否则客户端可以伪造转发头绕过基于 IP 的限流。
- 多行 `X-Forwarded-For` / `X-Real-IP` 会合并成单行后交给 Gin 统一解析。

### `/api` 失败鉴权限流

`/api` 默认按客户端限制失败鉴权：任意 1 分钟滚动窗口内最多 10 次失败，第 11 次携带非空凭据的请求返回 429，并带 `Retry-After`（最早失败退出窗口的秒数向上取整，最小 1）与 `Cache-Control: no-store`。

- 限流只在 `/api` 分组、鉴权之前生效；推理入口不挂载。
- 计数只发生在凭据非空且比较失败的 401；缺失头、非 Bearer、空凭据、处理器自身 401、5xx 不计数；成功不重置。
- 客户端身份来自 Gin 解析后的 `ClientIP`，因此必须按上面的要求配置反向代理与 `LLMIO_TRUSTED_PROXIES`。IPv4 按单地址，IPv6 按 /64 归一化。
- 状态保存在进程内存中：重启会清零；多实例或多副本各自计数。多副本部署建议在边缘或负载均衡层同时实施限流，不要依赖单实例内存计数。
- `LLMIO_ADMIN_AUTH_FAIL_LIMIT=0` 可关闭；`window` 与 `limit` 的非法值回退默认并记录 Error 日志。启动日志会打印生效的 limit、window 与可信代理。

### 管理接口专用头与代理配置

控制台通过 `X-LLMIO-Admin-Token: <TOKEN>`（原始令牌，不带 `Bearer ` 前缀）访问 `/api`；脚本与旧缓存前端仍可使用 `Authorization: Bearer <TOKEN>`。专用头存在时只比较该头，不回落 Bearer；`/api` 的 401 带 `WWW-Authenticate: Bearer realm="llmio"`。

反向代理必须转发 `X-LLMIO-Admin-Token`：

- Nginx 默认 `proxy_pass_request_headers on;`，会转发所有请求头。不要为该头设置空默认值，以免把未发送的请求变成"存在但为空"的专用头。
- Caddy 的 `reverse_proxy` 默认转发请求头。
- 反向代理默认不记录请求头。若启用了请求头日志，必须对 `X-LLMIO-Admin-Token` 与 `Authorization` 脱敏，例如 Nginx：

```nginx
map $http_x_llmio_admin_token $admin_token_logged {
    default "redacted";
    ""      "-";
}
map $http_authorization $authorization_logged {
    default "redacted";
    ""      "-";
}
log_format llmio_redacted '$remote_addr [$time_local] "$request" status=$status '
                          'admin_token=$admin_token_logged authorization=$authorization_logged';
access_log /var/log/nginx/llmio.access.log llmio_redacted;
```

Caddy 若自定义日志字段包含请求头，同样需要先脱敏。

兼容性与边界：

- 前端资源嵌入单二进制。旧缓存前端继续通过 Bearer 工作；新前端配旧后端不可用（旧后端忽略专用头并返回 401）。多副本滚动更新期间，请求可能短暂落到旧后端而收到 401。
- CORS 允许 `X-LLMIO-Admin-Token`，但只是浏览器跨域策略，不是鉴权边界。
- 专用头不缓解 XSS；控制台令牌仍保存在 `localStorage`。

curl 验收：

```bash
# 专用头与 Bearer 都应返回 200
curl -i http://localhost:7070/api/version -H "X-LLMIO-Admin-Token: $TOKEN"
curl -i http://localhost:7070/api/version -H "Authorization: Bearer $TOKEN"
# 专用头存在时只认专用头：应返回 401 且带 WWW-Authenticate
curl -i http://localhost:7070/api/version \
  -H "X-LLMIO-Admin-Token: wrong" -H "Authorization: Bearer $TOKEN"
# CORS 预检应允许专用头
curl -i -X OPTIONS http://localhost:7070/api/version \
  -H "Origin: https://console.example.com" \
  -H "Access-Control-Request-Method: GET" \
  -H "Access-Control-Request-Headers: X-LLMIO-Admin-Token"
```

## 数据、备份与恢复

所有持久化状态在 `./db` 目录：

| 文件 | 内容 |
|---|---|
| `llmio.db` | 提供商、模型、关联、密钥、配置、请求日志、请求正文。 |
| `llmio.db.bak` | 数据库压缩迁移前的备份（如果按约定放置）。 |
| `quota.config.json` | 配额与余量数据源配置，包含凭据。 |

备份步骤：

```bash
docker compose stop
cp -a db "db-backup-$(date +%Y%m%d-%H%M%S)"
docker compose start
```

先停止容器再复制，避免复制到写入中的数据库文件。恢复时停止容器，用备份目录替换 `db`，再启动。

`llmio.db.bak` 这个文件名有特殊含义：数据库压缩页面会自动探测它，并在迁移前检查它是否不小于当前数据库。不要把其他备份随意命名为这个文件。

## 资源与容量

- CPU 与内存：服务已在 100m CPU / 128Mi 内存的容器中启动并处理请求（Sealos 环境实测）。这是可运行的最低配置参考，不是性能承诺。
- 分析页：加载大量日志主要消耗 CPU 与磁盘 I/O。同一环境下，约 7.8 万条日志的分析页约需 22 秒。需要频繁查看大窗口时，应分配更多 CPU。
- 磁盘：主要由请求日志和请求正文占用。开启 IO 记录后，正文会显著增加占用。
- 数据库：SQLite 单写入者。不要对同一个 `db` 目录启动多个 LLMIO 实例。
- 文件句柄：大量并发流式请求会占用连接，按需调整容器的 `nofile` 限制。
- 日志保留：在控制台「系统配置」中设置保留天数与定时清理，避免磁盘无限增长。

## 安全建议

1. 设置足够长的随机 `TOKEN`，不要使用示例值。
2. 不要把 `7070` 直接暴露到公网；通过反向代理提供 TLS。
3. 如需分离控制台与推理凭据，设置 `LLMIO_ALLOW_ADMIN_TOKEN_INFERENCE=false`，并为推理客户端创建独立的 AuthKey。不要创建与 `TOKEN` 同值的 AuthKey。
4. 为不同客户端创建独立的 AuthKey，按模型限制权限，并设置有效期。
4. 定期轮换 `TOKEN` 与上游 API Key。
5. 保护 `./db` 目录：数据库和配额配置中包含上游凭据。
6. 不需要 IO 记录时保持关闭，减少敏感请求正文的落盘。
7. 反向代理若记录请求头，对 `X-LLMIO-Admin-Token` 与 `Authorization` 脱敏；不要将 `7070` 直接暴露到公网。
8. 控制台令牌保存在 `localStorage`，需防范 XSS；专用头不提供 XSS 防护。CORS 不是鉴权边界。
