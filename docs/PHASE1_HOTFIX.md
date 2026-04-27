# Phase 1 — 止血任务清单

> 目标：**不改架构**，修复阻止项目上生产的 bug。预计 1~2 天完成。

## 1. 准入标准（Phase 1 完成定义）

- [ ] 所有服务在收到 SIGTERM 后 30 秒内优雅停机
- [ ] 消费者 goroutine 可被正确关闭，无泄漏（通过 `go test -race` + pprof 验证）
- [ ] `grep -rn "panic(" internal/ | grep -v _test.go` 结果清零
- [ ] `grep -rn "logrus.Fatal" internal/ | grep -v main.go` 结果清零
- [ ] 硬编码 `localhost` 迁到配置（生产/本地通过 env 切换）
- [ ] 所有 Ack/Nack、`ObjectIDFromHex` 等错误返回值都被处理
- [ ] `go build ./...` 通过，`golangci-lint run` 通过
- [ ] 本地 `docker compose up` 后仍可跑通创建订单 → 支付完整链路

## 2. 任务清单（按 PR 拆分）

### PR-1: 修复 consumer goroutine 泄漏 + context 传播

**修改文件**：
- `internal/order/infrastructure/consumer/consumer.go`
- `internal/payment/infrastructure/consumer/consumer.go`
- `internal/kitchen/infrastructure/consumer/consumer.go`

**改造要点**：

```go
// Before
func NewConsumer(app app.Application) *Consumer { ... }

func (c *Consumer) Listen(ch *amqp.Channel) {
    // ...
    var forever chan struct{}
    go func() {
        for msg := range msgs {
            c.handle(context.Background(), msg)  // ❌ ctx 丢失
        }
    }()
    <-forever  // ❌ 永远阻塞
}

// After
type Consumer struct {
    app       app.Application
    ch        *amqp.Channel
    done      chan struct{}
    handleTTL time.Duration
}

func (c *Consumer) Start(ctx context.Context) error {
    msgs, err := c.ch.Consume(...)
    if err != nil {
        return fmt.Errorf("consume: %w", err)
    }
    for {
        select {
        case <-ctx.Done():
            close(c.done)
            return nil
        case msg, ok := <-msgs:
            if !ok {
                return errors.New("consumer channel closed")
            }
            c.handle(ctx, msg)
        }
    }
}

func (c *Consumer) handle(parent context.Context, msg amqp.Delivery) {
    // 从 MQ header 提取 tracing ctx
    ctx := broker.ExtractContext(parent, msg.Headers)
    ctx, cancel := context.WithTimeout(ctx, c.handleTTL)
    defer cancel()

    if err := c.app.Commands.HandleOrderCreated(ctx, ...); err != nil {
        logrus.WithError(err).Error("handle message")
        if nackErr := msg.Nack(false, true); nackErr != nil {
            logrus.WithError(nackErr).Error("nack message")
        }
        return
    }
    if ackErr := msg.Ack(false); ackErr != nil {
        logrus.WithError(ackErr).Error("ack message")
    }
}
```

**验收**：consumer 在 ctx cancel 后 1 秒内退出循环；无 goroutine 泄漏。

---

### PR-2: 三个 main 加上 graceful shutdown

**修改文件**：
- `internal/order/main.go`
- `internal/payment/main.go`
- `internal/stock/main.go`

**模板**（以 order 为例）：

```go
func main() {
    cfg := config.MustLoad()

    // setup logging, tracing, metrics
    logging.Setup(cfg)
    shutdown := tracing.Setup(cfg)
    defer shutdown()

    // root ctx tied to signals
    ctx, cancel := signal.NotifyContext(context.Background(),
        syscall.SIGINT, syscall.SIGTERM)
    defer cancel()

    // wire app
    app := wireApp(ctx, cfg)

    // start servers
    g, gctx := errgroup.WithContext(ctx)

    g.Go(func() error { return startGRPC(gctx, cfg, app) })
    g.Go(func() error { return startHTTP(gctx, cfg, app) })
    g.Go(func() error { return startConsumer(gctx, cfg, app) })

    if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
        logrus.WithError(err).Fatal("server exited")
    }
    logrus.Info("all servers stopped gracefully")
}
```

**关键**：
- 用 `errgroup` 统一管理多个 server
- HTTP 和 gRPC server 都需要 `Shutdown(ctx)`
- 消费者必须响应 ctx 退出（见 PR-1）

**验收**：
- `kill -TERM <pid>` 后进程在 30s 内退出
- HTTP 连接 drain，正在处理的请求完成
- 消费者处理完当前消息后退出

---

### PR-3: broker/consumer 错误不再 Fatal

**修改文件**：
- `internal/common/broker/rabbitmq.go`
- `internal/order/infrastructure/consumer/consumer.go`
- `internal/payment/infrastructure/consumer/consumer.go`

**改造**：

```go
// Before
func Connect(url string) *amqp.Connection {
    conn, err := amqp.Dial(url)
    if err != nil {
        logrus.Fatalf("dial: %v", err)  // ❌
    }
    return conn
}

// After
func Connect(ctx context.Context, cfg Config) (*amqp.Connection, error) {
    conn, err := dialWithRetry(ctx, cfg)
    if err != nil {
        return nil, fmt.Errorf("rabbitmq connect: %w", err)
    }
    return conn, nil
}
```

Caller 决定错误处理，main 可以选择 Fatal 或重试。

**验收**：`grep -rn "logrus.Fatal\|log.Fatal" internal/common/` 结果为空。

---

### PR-4: 消除 panic("implement me")

**修改文件**：
- `internal/stock/adapters/stock_mysql_repository.go:24`

**选择**：
1. **补全实现**（如果功能需要）
2. **标记接口**（如果是历史接口变更未清理）：
   ```go
   func (r *stockMySQLRepository) SomeMethod(...) error {
       return domain.ErrNotImplemented
   }
   ```
3. **删除方法**（如果接口里可以去掉）

结合代码逻辑选择，优先补齐实现。

**验收**：`grep -rn "panic(" internal/ | grep -v _test.go` 为空。

---

### PR-5: 硬编码 localhost 迁到配置

**修改文件**：
- `internal/payment/infrastructure/processor/stripe.go:27`
- `internal/order/http.go:52`
- `internal/common/config/global.yaml` 补齐字段

**改造**：

```yaml
# global.yaml
payment:
  stripe:
    api_key: "${STRIPE_API_KEY}"
    success_url: "${PAYMENT_SUCCESS_URL:-http://localhost:8080/success}"
    cancel_url: "${PAYMENT_CANCEL_URL:-http://localhost:8080/cancel}"
```

代码里读取：
```go
type Processor struct { successURL, cancelURL string }
func NewProcessor(cfg config.Payment) *Processor { ... }
```

**验收**：`grep -rn "localhost" internal/` 在非测试代码中为空。

---

### PR-6: 修复错误吞掉

**修改文件**：
- `internal/stock/adapters/stock_mysql_repository.go:71`（影子变量）
- `internal/order/adapters/order_mongo_repository.go:73`（`_` 吞 err）
- `internal/order/adapters/order_mongo_repository.go:104-110`（AbortTransaction）
- 所有 `msg.Ack() / msg.Nack()` 点

**改造原则**：
- 错误一律 return 或 log 后继续（明确二选一）
- 不允许 `_ = xxx()`，除非注释说明为什么安全

**验收**：`go vet ./...` + `errcheck ./...` 通过。

---

## 3. 本阶段后的 smoke test

1. 起 docker-compose
2. 启动四个服务
3. 创建订单 → 检查 kitchen 接收到消息
4. 模拟支付成功 → 检查订单状态更新
5. `kill -TERM` 每个服务 → 观察日志是否优雅停机
6. `pprof` 看 goroutine 数量稳定

## 4. 不在 Phase 1 做的事

以下 Phase 2 再处理：

- 合并 `entity/` 与 `domain/`
- 合并 `adapters/` 与 `infrastructure/`
- 把 domain 里的 Stripe 依赖移出去
- 删除 `convertor/`
- 重命名 `gprc.go` → `grpc.go`（因为会影响多个文件的 import，留给 Phase 2）

## 5. 风险提示

- 引入 `errgroup` 是新依赖，需确认 `golang.org/x/sync` 已在 go.mod（大概率已在）
- Consumer 改造后，集成联调需覆盖：单消息处理失败、MQ 断连、ctx cancel 三种路径
- Graceful shutdown 的 30s 超时需与 K8s `terminationGracePeriodSeconds` 对齐（Phase 3 设置）
