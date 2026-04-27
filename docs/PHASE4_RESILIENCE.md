# Phase 4 — 健壮性与可靠性

> 目标：消息可靠投递、消费幂等、限流熔断。按需推进，不设硬性工期。

**前置**：Phase 1~3 已完成。服务已可部署、可观测。

## 1. 准入标准（Phase 4 完成定义）

- [ ] 订单创建使用 Transactional Outbox，保证"订单入库"与"事件发布"原子性
- [ ] 所有消费者幂等（重复消费同一 message id 不产生副作用）
- [ ] 所有消费者配置 DLQ，消息处理失败超过阈值进入死信
- [ ] 所有对外 gRPC / HTTP 调用有超时和重试（带 backoff）
- [ ] 关键下游（stock、payment）调用有断路器
- [ ] 所有敏感配置从 K8s Secret / env 加载，不再明文 yaml
- [ ] 启动时 config 校验，非法配置直接拒绝启动

## 2. 任务清单

### PR-1：Transactional Outbox

**问题**：当前 `app/command/create_order.go` 里先写 mongo 再发 MQ，若进程在之间崩溃，订单存在但事件丢失。

**做法**：

1. **新增 outbox collection/table**：
   ```
   outbox:
     id, aggregate_id, event_type, payload, created_at,
     published_at (nullable), attempts, next_retry_at
   ```

2. **写入改为同一事务**：
   ```go
   // application
   err := uow.Do(ctx, func(tx UoW) error {
       if err := tx.Orders().Create(ctx, order); err != nil { return err }
       return tx.Outbox().Append(ctx, domain.OrderCreated{...})
   })
   ```

3. **后台 relay 进程**：
   - 每 N 秒 scan outbox 中 `published_at IS NULL`
   - 逐条发 MQ，成功后更新 `published_at`
   - 失败则 `attempts++` + 指数退避 `next_retry_at`

4. **注意顺序**：同一 aggregate_id 的事件按 id 升序发（保序）

**新增文件**：
- `internal/order/infrastructure/outbox/mongo_outbox.go`
- `internal/order/infrastructure/outbox/relay.go`
- `internal/common/outbox/contract.go`（跨服务通用接口）

---

### PR-2：消费者幂等

**问题**：当前 consumer 如果处理后 ack 失败，broker 会重投，导致重复处理。

**做法**：

1. **消息带上 `message_id`**（由 producer 生成，UUID 或 snowflake）
2. **消费端维护已处理集合**：
   ```sql
   -- processed_messages
   message_id VARCHAR PRIMARY KEY,
   service VARCHAR,
   processed_at TIMESTAMP
   ```
3. **处理前查表**：
   ```go
   if seen, _ := store.Seen(ctx, msgID); seen {
       msg.Ack()  // 幂等：直接 ack 不再处理
       return
   }
   // 在事务里处理业务 + 记录 message_id
   uow.Do(ctx, func(tx) error {
       if err := business(tx); err != nil { return err }
       return tx.Processed().Insert(ctx, msgID)
   })
   ```

4. **定期清理**（比如保留 7 天）

---

### PR-3：DLQ 与重试策略

**做法**：

1. **RabbitMQ queue 声明带参数**：
   ```go
   ch.QueueDeclare("order.created", true, false, false, false, amqp.Table{
       "x-dead-letter-exchange":    "dlx",
       "x-dead-letter-routing-key": "order.created.dlq",
       "x-max-length":              1000000,
   })
   ```

2. **消费端处理失败**：
   - 可重试错误（暂时网络故障） → Nack + requeue
   - 不可重试错误（业务冲突） → Nack 不 requeue → 进 DLQ

3. **DLQ 有专门的 consumer**：
   - 记日志、发告警
   - 可选：人工介入后重新入队

---

### PR-4：超时 & 重试 & 断路器

**下游调用**（order → stock gRPC、payment → stripe HTTP）：

```go
// 超时：在 ctx 上
ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
defer cancel()

// 重试（只对幂等调用）
err := retry.Do(
    func() error { return stockCli.CheckStock(ctx, ...) },
    retry.Attempts(3),
    retry.Delay(100*time.Millisecond),
    retry.DelayType(retry.BackOffDelay),
    retry.RetryIf(isRetryable),
)

// 断路器
cb := gobreaker.NewCircuitBreaker(gobreaker.Settings{
    Name:        "stock",
    MaxRequests: 5,
    Interval:    10*time.Second,
    Timeout:     30*time.Second,
})
result, err := cb.Execute(func() (interface{}, error) { ... })
```

**推荐库**：
- 重试：`github.com/avast/retry-go/v4`
- 断路器：`github.com/sony/gobreaker`

**原则**：
- 只对读操作/幂等写操作重试
- 断路器避免雪崩：下游挂了不要继续打
- 重试必须带 jitter 避免惊群

---

### PR-5：配置从 env/secret 加载

**当前**：`global.yaml` 里明文写着数据库密码、Stripe key。

**做法**：

1. **yaml 只保留非敏感 + 默认值**：
   ```yaml
   mongo:
     uri: "${MONGO_URI}"
   stripe:
     api_key: "${STRIPE_API_KEY}"
   ```

2. **viper 支持 env 替换**：
   ```go
   v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
   v.AutomaticEnv()
   ```

3. **K8s Secret 注入**：
   ```yaml
   envFrom:
   - secretRef: { name: order-secret }
   ```

4. **启动时校验**：
   ```go
   type Config struct {
       Mongo MongoConfig `validate:"required"`
       // ...
   }
   if err := validator.New().Struct(cfg); err != nil {
       return fmt.Errorf("invalid config: %w", err)
   }
   ```

---

### PR-6：限流（可选）

如果有接入外部流量，在 ports 层加 rate limit：

```go
limiter := rate.NewLimiter(rate.Every(time.Second), 100)
http.HandleFunc("/api/orders", func(w, r) {
    if !limiter.Allow() {
        http.Error(w, "too many requests", 429)
        return
    }
    handler(w, r)
})
```

推荐：`golang.org/x/time/rate`

## 3. 不做的事

以下不在 Phase 4 范围内（视业务需要再做）：

- Saga / 分布式事务
- Event sourcing
- Read model / CQRS 读写分离
- 灰度发布、金丝雀部署
- 多机房、异地多活

## 4. 验收 smoke test

1. 强制在 outbox relay 前 kill order 服务 → 重启后消息仍然发出
2. 同一条 MQ 消息发两次 → 消费者只处理一次
3. 消息处理连续失败 N 次 → 进入 DLQ
4. stock 服务下线 → order 断路器打开 → 请求快速失败而非挂起
5. 非法 config 启动服务 → 直接退出并打印哪里错

## 5. 风险

| 风险 | 缓解 |
|------|------|
| outbox relay 进程 crash 导致消息积压 | 多副本 + 看门狗监控 `published_at IS NULL` 的条数 |
| 幂等表无限增长 | 定期清理 + 索引 |
| 重试放大下游压力 | 带 jitter；配合断路器 |
| 断路器状态在多副本间不共享 | 每个副本独立，通过监控可观测 |
| 配置校验过严导致重启循环 | 先 warn 后 error，逐步收紧 |
