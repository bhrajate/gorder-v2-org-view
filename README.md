# gorder-v2

DDD 微服务示例：订单 / 支付 / 库存 / 厨房四个有界上下文，通过 gRPC 同步通信 + RabbitMQ 异步事件协作。

## 系统架构

```
                      ┌──────────┐
                      │ customer │
                      └────┬─────┘
                           │ HTTP
                           ▼
                      ┌──────────┐       gRPC       ┌──────────┐
                      │  order   │ ──────────────▶  │  stock   │
                      └──┬──┬────┘                  └──────────┘
                         │  │  order.created (MQ)
                         │  └──────────────────────▶┌──────────┐
                         │                          │ payment  │──▶ Stripe
                         │                          └────┬─────┘
                         │     order.paid (MQ)           │
                         │◀──────────────────────────────┘
                         │
                         │ order.paid (MQ, fanout)
                         ▼
                      ┌──────────┐
                      │ kitchen  │
                      └──────────┘
```

## 目录结构

```
.
├── api/                      # OpenAPI / proto 定义
├── deploy/
│   ├── docker/               # 每个服务的 multi-stage Dockerfile
│   └── k8s/base/             # Kustomize base
├── docs/                     # 改造方案与架构文档（详见 docs/README.md）
├── internal/
│   ├── common/               # 跨服务共享（broker / server / tracing / metrics / logging / config / decorator）
│   ├── order/                # 订单上下文（Mongo, HTTP+gRPC）
│   ├── payment/              # 支付上下文（Stripe, HTTP）
│   ├── stock/                # 库存上下文（MySQL, gRPC）
│   └── kitchen/              # 厨房上下文（consumer only）
└── scripts/                  # 代码生成与 lint 脚本
```

每个服务内部遵循统一 DDD 骨架（见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)）：

```
<service>/
├── main.go                # signal handling + errgroup + wireApp
├── app/                   # use cases (command / query), 出站 ports 接口
├── domain/<ctx>/          # 聚合根 / 值对象 / 仓储接口（零外部 SDK）
├── infrastructure/        # 出站适配器（persistence / messaging / grpcclient / processor）
└── ports/                 # 入站适配器（HTTP / gRPC handler，仅协议转换）
```

## 本地快速启动

前置：Docker、Docker Compose、Go 1.23+。

```bash
# 1. 启动依赖（consul, rabbitmq, jaeger, mongo, mysql, redis, prometheus, grafana）
docker compose up -d

# 2. 起四个服务（每个一个终端，或用 tmux / goreman）
cd internal/order   && go run .
cd internal/stock   && go run .
cd internal/payment && go run .
cd internal/kitchen && go run .

# 3. 创建一个订单（假设 stock 里有 item1）
curl -XPOST http://127.0.0.1:8282/api/customer/cust-1/orders \
  -H 'Content-Type: application/json' \
  -d '{"customer_id":"cust-1","items":[{"id":"item1","quantity":1}]}'
```

观测：
- Jaeger UI: http://localhost:16686
- RabbitMQ UI: http://localhost:15672（guest/guest）
- Mongo Express: http://localhost:8082
- Prometheus: http://localhost:9090
- Grafana: http://localhost:3000

## 生产部署

### 构建镜像

```bash
docker build -t gorder/order   -f deploy/docker/order.Dockerfile   .
docker build -t gorder/payment -f deploy/docker/payment.Dockerfile .
docker build -t gorder/stock   -f deploy/docker/stock.Dockerfile   .
docker build -t gorder/kitchen -f deploy/docker/kitchen.Dockerfile .
```

构建上下文是仓库根（因为 service go.mod 里用了 `replace ../common`）。

### 部署到 K8s

```bash
kubectl apply -k deploy/k8s/base
```

会创建 `gorder` namespace，四个 Deployment + Service，以及 ConfigMap / Secret。**`deploy/k8s/base/secrets.yaml` 是占位符**，生产须替换为 Sealed-Secrets / External Secrets / Vault CSI。

## 配置与环境变量

所有配置通过 `internal/common/config/global.yaml` + viper 加载。容器里通过环境变量 `VIPER_CONFIG_PATH=/etc/gorder` 指向挂载的 ConfigMap。任何 yaml 键都可以用等价的大写环境变量覆盖，规则：`a.b-c` → `A_B_C`。

关键变量：

| 变量 | 说明 |
|---|---|
| `VIPER_CONFIG_PATH` | global.yaml 所在目录；默认通过源码相对路径定位（仅本地） |
| `SERVICE_NAME` | 注入到日志 `service` 字段 |
| `ENV` | 注入到日志 `env` 字段（K8s 里自动用 namespace） |
| `STRIPE_KEY` | Stripe API key |
| `ENDPOINT_STRIPE_SECRET` | Stripe webhook 签名校验 |
| `RABBITMQ_PASSWORD` / `MONGO_PASSWORD` / `MYSQL_PASSWORD` | 敏感值；生产走 Secret |

## 可观测性

- **Trace**：OpenTelemetry + Jaeger。HTTP / gRPC / RabbitMQ 跨进程传播，日志自动带上 `trace_id` / `span_id`
- **Metrics**：Prometheus。所有服务都暴露 `/metrics`（HTTP 服务在业务端口；stock / kitchen 在 admin 端口）。指标包括：
  - `gorder_command_duration_seconds{service,command,status}`
  - `gorder_query_duration_seconds{service,query,status}`
  - `gorder_decorator_events_total{service,kind,action,outcome}`
  - `gorder_events_published_total{service,event}`
  - 以及标准 Go runtime collectors
- **Logs**：结构化 JSON（logrus + 自定义 hook）。字段包含 `time, severity, message, service, env, trace_id, span_id`
- **Health**：`/healthz`（liveness）、`/readyz`（readiness，检查 Mongo/RabbitMQ 等依赖）

## 改造背景

本仓库经历了一次系统性改造（Phase 1 ~ 3 已完成）：

1. **Phase 1 止血**：消除 goroutine 泄漏、进程秒退、`panic("implement me")`、`logrus.Fatal` 级联
2. **Phase 2 DDD 收敛**：删除 `entity/`、`adapters/`、`convertor/`，领域模型统一到 `domain/`，Application 通过 ports 接口依赖基础设施
3. **Phase 3 生产化**：Dockerfile + K8s manifest + 健康检查 + 真实 Prometheus metrics + 结构化日志

详见 [docs/REFACTORING_PLAN.md](docs/REFACTORING_PLAN.md)。

## 开发

```bash
make gen      # 重新生成 proto / openapi
make fmt      # goimports
make lint     # golangci-lint
```

每个服务独立 `go build ./...` / `go vet ./...` / `go test ./...`。`internal/common` 是其他服务的共享模块，通过 `replace` 本地链接。
