# gorder-v2 问题审计清单

> 版本：v1.0 ｜ 审计日期：2026-04-25

本文档列出本次代码审计发现的全部问题。每项问题标注：**文件路径:行号、严重程度、描述、建议**。严重程度定义：

- **Critical (P0)**：必然导致生产故障（进程崩溃、数据丢失、goroutine 泄漏、安全）
- **High (P1)**：高概率故障（错误吞掉、context 丢失、硬编码、DDD 基本违规）
- **Medium (P2)**：可能性问题（资源效率、可维护性）
- **Low (P3)**：风格/微优化

## 1. Critical 级别（必须在 Phase 1 解决）

| # | 位置 | 描述 | 建议 |
|---|------|------|------|
| C1 | `internal/order/infrastructure/consumer/consumer.go:40-46` | `var forever chan struct{}` 后 `<-forever` 永久阻塞，goroutine 泄漏，服务无法停机 | 用 `context.Done()` 控制循环；实现 `Stop()` |
| C2 | `internal/payment/infrastructure/consumer/consumer.go:38-44` | 同 C1 | 同 C1 |
| C3 | `internal/order/main.go:59-77` | 启动 goroutine 后 main 直接返回，进程立即退出 | 加 `signal.Notify` + `Server.Shutdown` |
| C4 | `internal/payment/main.go` | 同 C3，无 graceful shutdown | 同 C3 |
| C5 | `internal/stock/main.go` | 同 C3 | 同 C3 |
| C6 | `internal/common/broker/rabbitmq.go:29-44` | 初始化失败直接 `logrus.Fatal`，吞掉错误链 | 改为 `return nil, err`，caller 决定是否 Fatal |
| C7 | `internal/order/infrastructure/consumer/consumer.go:30,34,38` | 消费者启动时 Fatal 导致整个进程级联挂 | 返回 error 给 main；main 决策是否终止 |
| C8 | `internal/order/infrastructure/consumer/consumer.go:50` | 使用 `context.Background()` 替代上游 ctx，trace 断裂 | 从 amqp.Delivery header 注入 ctx |
| C9 | `internal/payment/infrastructure/consumer/consumer.go:49` | 同 C8 | 同 C8 |
| C10 | `internal/stock/adapters/stock_mysql_repository.go:24` | 生产代码 `panic("implement me")` | 补全实现 or 返回 `ErrNotImplemented` |
| C11 | `internal/order/domain/order/order.go:8` | Domain 层硬依赖 stripe-go SDK（违反 DDD 最核心原则） | 在 payment adapter 抽象 `PaymentGateway`；Domain 只用枚举状态 |

## 2. High 级别（Phase 1 末或 Phase 2 初解决）

| # | 位置 | 描述 | 建议 |
|---|------|------|------|
| H1 | `internal/payment/infrastructure/processor/stripe.go:27` | 硬编码 `localhost` 成功回调 URL | 从 viper 读取 `payment.success_url` |
| H2 | `internal/order/http.go:52` | 硬编码 localhost 回调 | 同 H1 |
| H3 | `internal/stock/adapters/stock_mysql_repository.go:71` | 影子变量 `err := json.Unmarshal(...)` 掩盖 outer err | 去掉 `:=` |
| H4 | `internal/order/adapters/order_mongo_repository.go:73` | `primitive.ObjectIDFromHex(id)` 的 err 被 `_` 吞掉 | 检查并返回 |
| H5 | `internal/order/infrastructure/consumer/consumer.go:58-60` | `Ack()` / `Nack()` 返回值被忽略 | 至少打日志，必要时告警 |
| H6 | `internal/payment/infrastructure/consumer/consumer.go:35` | `logrus.Warnf` 后继续处理可能导致 nil channel 崩溃 | 改为 return error |
| H7 | 所有服务的 `entity/` + `domain/` 并存 | 双领域模型，产生 `convertor/` 转换地狱 | 统一到 `domain/`，删 `entity/`、`convertor/` |
| H8 | `adapters/` 与 `infrastructure/` 职责重叠 | `order/adapters/order_mongo_repository.go` 是仓储实现，`order/infrastructure/consumer/` 是消费者接入，两者应同属 infrastructure | 合并目录，按 DDD 统一为 `infrastructure/persistence|messaging|grpc_client` |
| H9 | `internal/common/metrics/todo_metrics.go` | TodoMetrics mock 占位，从未真正接入 | 引入真实 Prometheus counter/histogram |
| H10 | `internal/common/server/gprc.go` | 拼写错误 `gprc` → 应为 `grpc` | 重命名文件 |
| H11 | `internal/order/app/command/create_order.go:92` | MQ header 注入逻辑写在 application 层 | 移到 broker adapter |
| H12 | `internal/order/adapters/order_mongo_repository.go:31,32` | viper 调用在 adapter 初始化时执行（全局状态污染） | 构造函数显式传入 config |
| H13 | 四个服务 main | 没有健康检查端点 `/healthz` `/readyz` | 加到 common/server |
| H14 | 生产代码无 Dockerfile | 仅有 docker-compose 外部依赖 | 为每个服务加 multi-stage Dockerfile |
| H15 | 无 K8s manifest | 不可部署到集群 | 加 `deploy/k8s/` |

## 3. Medium 级别（Phase 2~3 逐步清理）

| # | 位置 | 描述 | 建议 |
|---|------|------|------|
| M1 | `internal/common/` 中 logrus 版本 v1.8.1，其它模块 v1.9.3 | 版本漂移 | 统一到 v1.9.3 |
| M2 | `internal/order/adapters/order_mongo_repository.go:51` | `InsertedID` cast 后赋值，语义混乱 | 封装到 mapper |
| M3 | `internal/order/adapters/order_mongo_repository.go:104-110` | defer 中调用 `session.AbortTransaction()` 未检查返回值 | 至少打日志 |
| M4 | `internal/order/app/command/create_order.go:66` | 每次创建订单都 `QueueDeclare` | 挪到启动阶段一次声明 |
| M5 | `internal/order/app/command/create_order.go:113` | `status.Convert(err).Err()` 转换 gRPC error 丢信息 | 用 `errors.Is/As` 结合 status code |
| M6 | `internal/order/service/application.go:68` | ctx timeout 后立即 cancel，无二次利用 | 重新设计生命周期 |
| M7 | `internal/order/app/command/create_order.go:71-73` | span 创建在 application 层，跨边界 trace 断裂 | span 跟随协议边界（ports / adapter） |
| M8 | `internal/common/logging/logrus.go` | 没有统一结构化字段约定 | 定义 field 规范（service、env、trace_id） |
| M9 | 测试文件仅 2 个 | 覆盖率极低 | Phase 3 补齐 |
| M10 | 根 `README.md` 内容仅一行 | 新人无法上手 | Phase 3 重写 |

## 4. Low 级别（随手修）

| # | 位置 | 描述 |
|---|------|------|
| L1 | `internal/common/discovery/consul/consul.go:20-41` | `sync.Once` + initErr 状态管理可简化 |
| L2 | `internal/common/broker/rabbitmq.go:22` | `maxRetryCount` 全局变量 |
| L3 | 多处 `logrus` 直接使用 | 应通过 facade 注入 |

## 5. DDD 层级违规总表

| 违规类型 | 出现位置 | 影响 |
|---------|---------|------|
| Domain 依赖外部 SDK | `order/domain/order/order.go` 引入 stripe-go | Domain 无法独立测试，违反依赖倒置 |
| 双领域模型 | `order/entity/` 与 `order/domain/` 并存 | 产生大量 convertor，维护噩梦 |
| 基础设施分散在两目录 | `adapters/` 与 `infrastructure/` 同时存在 | 新人分不清该往哪放 |
| Application 触碰协议细节 | `app/command/create_order.go` 里写 MQ header 注入 | 无法切换 broker |
| Ports 有业务逻辑 | `order/ports/grpc.go` 混入业务 | 协议替换成本高 |
| 全局 viper 调用 | `adapters/order_mongo_repository.go` init 时读 viper | 不可测；顺序依赖 |

## 6. Top 10 修复优先级

> 从"生产事故可能性 × 修复难度"综合得出

1. **goroutine 永久阻塞 → 无法停机**（C1, C2）
2. **main 直接退出 → 服务启不起来**（C3, C4, C5）
3. **broker / consumer Fatal 级联**（C6, C7）
4. **Domain 依赖 Stripe**（C11） — 架构红线
5. **`panic("implement me")`**（C10）
6. **context 丢失 → trace 断裂 / 超时失效**（C8, C9）
7. **硬编码 localhost**（H1, H2）
8. **错误被吞（Ack/Nack、ObjectIDFromHex、影子变量）**（H3, H4, H5）
9. **伪 DDD：entity+domain 并存**（H7）
10. **adapters / infrastructure 目录重叠**（H8）

## 7. 下一步

- Phase 1 修复 C1~C11、H1~H6 → 参见 [PHASE1_HOTFIX.md](./PHASE1_HOTFIX.md)
- Phase 2 解决 H7~H12 → 参见 [PHASE2_DDD.md](./PHASE2_DDD.md)
- Phase 3 解决 H9、H13~H15、M8~M10 → 参见 [PHASE3_PRODUCTION.md](./PHASE3_PRODUCTION.md)
