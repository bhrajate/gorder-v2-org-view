# Phase 3 — 生产化

> 目标：可部署、可观测、可测试。预计 2~3 天。

**前置**：Phase 1 + Phase 2 已完成。

## 1. 准入标准（Phase 3 完成定义）

- [ ] 每个服务都有 multi-stage Dockerfile，镜像体积 ≤ 50MB
- [ ] `deploy/k8s/` 下每个服务有 Deployment / Service / ConfigMap / Secret 模板
- [ ] 所有服务暴露 `/healthz`（liveness）与 `/readyz`（readiness）
- [ ] Prometheus 能抓到每个服务的业务 + RED metrics
- [ ] Jaeger 能看到创建订单 → 支付 → kitchen 的完整 trace（跨 HTTP、gRPC、MQ）
- [ ] 结构化日志统一格式（JSON，带 `service`、`env`、`trace_id`、`span_id`）
- [ ] 根 README 可让新人在 30 分钟内本地跑通
- [ ] 关键链路有集成测试，CI 可重复运行

## 2. 任务清单

### PR-1：Dockerfile

**位置**：每个服务一个，放在 `internal/<service>/Dockerfile`（或项目根下的 `deploy/docker/<service>.Dockerfile`）。

**模板**（multi-stage）：

```dockerfile
# build stage
FROM golang:1.22-alpine AS builder
WORKDIR /src
COPY go.work go.work.sum ./
COPY internal/common ./internal/common
COPY internal/order ./internal/order
# 对应服务的 go.mod
WORKDIR /src/internal/order
RUN go mod download
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/order .

# runtime stage
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/order /order
COPY internal/common/config/global.yaml /etc/gorder/global.yaml
USER nonroot:nonroot
ENTRYPOINT ["/order"]
```

**要点**：
- distroless 基础镜像
- 非 root 用户运行
- 静态二进制（CGO_ENABLED=0）
- `-ldflags="-s -w"` 去除符号表
- 不打包测试、docs、git

**验收**：`docker build -t gorder-order -f deploy/docker/order.Dockerfile . && docker run --rm gorder-order` 可启动（会因配置/下游依赖失败，但能跑到配置阶段）

---

### PR-2：健康检查端点

**修改**：`internal/common/server/http.go`

```go
func NewHTTP(cfg Config, app app.Application) *http.Server {
    r := chi.NewRouter()
    r.Get("/healthz", func(w, r) { w.WriteHeader(200) })   // liveness
    r.Get("/readyz", func(w, r) {
        if !app.Ready() { w.WriteHeader(503); return }
        w.WriteHeader(200)
    })
    r.Mount("/api", apiRouter(app))
    return &http.Server{Addr: cfg.Addr, Handler: r}
}
```

- **liveness**：进程活着就 200（用来被 K8s 重启）
- **readiness**：依赖（DB、MQ）就绪才 200（用来决定是否纳入 LB）

**application 层加 `Ready()`**：
```go
func (a *Application) Ready() bool {
    return a.orderRepo.Ping(ctx) == nil && a.broker.Ping() == nil
}
```

---

### PR-3：K8s manifest

**目录**：
```
deploy/k8s/
├── base/
│   ├── order/
│   │   ├── deployment.yaml
│   │   ├── service.yaml
│   │   ├── configmap.yaml
│   │   └── kustomization.yaml
│   ├── payment/...
│   ├── stock/...
│   └── kitchen/...
└── overlays/
    ├── local/
    ├── staging/
    └── prod/
```

**deployment.yaml 关键字段**：
```yaml
spec:
  replicas: 2
  template:
    spec:
      terminationGracePeriodSeconds: 30
      containers:
      - name: order
        image: gorder-order:{{VERSION}}
        ports:
        - containerPort: 8080
        livenessProbe:
          httpGet:
            path: /healthz
            port: 8080
          initialDelaySeconds: 10
          periodSeconds: 10
        readinessProbe:
          httpGet:
            path: /readyz
            port: 8080
          initialDelaySeconds: 5
          periodSeconds: 5
        resources:
          requests: { memory: "64Mi", cpu: "50m" }
          limits:   { memory: "256Mi", cpu: "500m" }
        envFrom:
        - configMapRef: { name: order-config }
        - secretRef:    { name: order-secret }
```

**关键点**：
- `terminationGracePeriodSeconds: 30` 配合 Phase 1 的 graceful shutdown
- resources 先设保守值，后续根据 metrics 调整
- 敏感配置从 Secret，非敏感从 ConfigMap

---

### PR-4：结构化日志统一

**修改**：`internal/common/logging/logrus.go`

**目标格式**：
```json
{
  "time": "2026-04-25T10:00:00Z",
  "level": "info",
  "service": "order",
  "env": "prod",
  "trace_id": "abc...",
  "span_id": "def...",
  "msg": "order created",
  "order_id": "ord_123"
}
```

**改造**：
```go
func Setup(cfg Config) {
    logrus.SetFormatter(&logrus.JSONFormatter{
        TimestampFormat: time.RFC3339Nano,
    })
    logrus.AddHook(&tracingHook{})  // 自动注入 trace_id/span_id
    logrus.WithFields(logrus.Fields{
        "service": cfg.Service,
        "env":     cfg.Env,
    })
}
```

**middleware**：在 HTTP/gRPC 入口从 ctx 提取 trace，绑到 logger 实例（`log := logrus.WithContext(ctx)`）

**禁止**：包级 `logrus.Info` 直接用。改为 `log := logging.FromCtx(ctx); log.Info(...)`

---

### PR-5：真正的 Prometheus metrics

**当前**：`internal/common/metrics/todo_metrics.go` 是 mock。

**改造**：

```go
// internal/common/metrics/metrics.go
package metrics

var (
    RequestDuration = prometheus.NewHistogramVec(
        prometheus.HistogramOpts{
            Name: "request_duration_seconds",
            Buckets: prometheus.DefBuckets,
        },
        []string{"service", "method", "status"},
    )
    CommandDuration = prometheus.NewHistogramVec(
        prometheus.HistogramOpts{Name: "command_duration_seconds"},
        []string{"service", "command", "status"},
    )
    EventsPublished = prometheus.NewCounterVec(
        prometheus.CounterOpts{Name: "events_published_total"},
        []string{"service", "event"},
    )
)

func init() {
    prometheus.MustRegister(RequestDuration, CommandDuration, EventsPublished)
}
```

**暴露**：在 HTTP server 上挂 `/metrics`：
```go
r.Handle("/metrics", promhttp.Handler())
```

**接入 decorator**：`internal/common/decorator/metrics.go` 用真实 metrics。

**prometheus/prometheus.yml** 需要配置 scrape targets：
```yaml
scrape_configs:
- job_name: gorder
  static_configs:
  - targets: ['order:8080', 'payment:8080', 'stock:8080', 'kitchen:8080']
```

---

### PR-6：OTel tracing 跨边界传播

**当前**：`internal/common/tracing/jaeger.go` 已初始化 OTel，但跨 MQ 不传。

**改造 broker**：
```go
// publisher
func Publish(ctx context.Context, msg []byte) error {
    headers := amqp.Table{}
    otel.GetTextMapPropagator().Inject(ctx, amqpHeaderCarrier(headers))
    return ch.PublishWithContext(ctx, ..., amqp.Publishing{Headers: headers, Body: msg})
}

// consumer
func ExtractContext(parent context.Context, headers amqp.Table) context.Context {
    return otel.GetTextMapPropagator().Extract(parent, amqpHeaderCarrier(headers))
}
```

**gRPC**：使用 `otelgrpc.UnaryServerInterceptor()` 和 `otelgrpc.UnaryClientInterceptor()`。

**HTTP**：使用 `otelhttp.NewHandler(h, "service")`。

**验收**：Jaeger UI 可看到一条 trace 贯穿 HTTP → gRPC(order→stock) → MQ(order→kitchen)。

---

### PR-7：集成测试

**新增**：`tests/integration/`（独立 module）

**用 testcontainers-go**：
```go
func TestCreateOrder(t *testing.T) {
    ctx := t.Context()
    mongo := setupMongo(t, ctx)       // testcontainer
    rabbit := setupRabbit(t, ctx)
    stockStub := setupStockStub(t)    // fake gRPC server

    app := startOrderApp(t, orderCfg{mongo, rabbit, stockStub})

    // create order
    resp := http.Post(app.HTTPAddr+"/api/orders", ...)
    assert.Equal(t, 200, resp.StatusCode)

    // assert: order in mongo
    // assert: message published to rabbit
}
```

**覆盖的关键链路**：
- 创建订单（order → stock → order → MQ）
- 支付成功（payment → MQ → order）
- kitchen 消费订单创建事件

**CI**：GitHub Actions / GitLab CI 跑这些测试（testcontainers 需要 docker-in-docker 或 dind）

---

### PR-8：README 与文档

**根 README.md** 重写：
```markdown
# gorder-v2

> 教学用 DDD 微服务示例：订单 / 支付 / 库存 / 厨房

## 本地快速启动

```bash
docker compose up -d            # 起依赖（mongo, rabbit, mysql, redis, consul, jaeger, prom, grafana）
make run-all                    # 启动四个 Go 服务
curl -XPOST localhost:8080/api/orders -d '{...}'
```

## 开发文档

- [改造方案总览](docs/REFACTORING_PLAN.md)
- [架构规范](docs/ARCHITECTURE.md)
- ...
```

**每个服务加 README**：`internal/order/README.md` 说明该服务的职责、聚合、事件。

## 3. 额外补强

- **配置校验**：启动时用 `validator` tag 校验 config struct
- **版本号**：二进制内嵌 `-ldflags "-X main.Version=${VERSION}"`，`/version` 端点返回
- **pprof**：绑到 `/debug/pprof`（仅内网暴露，或独立端口）
- **golangci-lint 加严**：Phase 3 末启用 `errcheck`、`gosec`、`gocritic`

## 4. 风险

| 风险 | 缓解 |
|------|------|
| Dockerfile 多模块 go.work 编译复杂 | 先确认 go.work 布局；必要时切成 context=repo root |
| K8s 首次部署失败 | 先在 kind / minikube 验证 |
| testcontainers 在 CI 慢 | 缓存镜像；关键链路覆盖即可，不追求全量 |
| OTel propagator 版本不匹配 | 锁定到同一 otel-go 版本 |
