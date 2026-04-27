# Phase 2 — DDD 结构收敛

> 目标：删除伪 DDD、统一领域模型、规范目录。预计 3~5 天。

**前置**：Phase 1 已完成。所有服务可优雅停机、无 panic、无 Fatal。

## 1. 准入标准（Phase 2 完成定义）

- [ ] 所有服务的 `entity/` 目录已删除
- [ ] 所有服务的 `adapters/` 目录已删除（内容迁至 `infrastructure/`）
- [ ] 所有服务的 `convertor/` 目录已删除
- [ ] `internal/order/domain/order/order.go` 无任何第三方 SDK 依赖
- [ ] Application 层不再直接调用 Stripe、Mongo、AMQP 等具体 SDK
- [ ] `internal/common/server/gprc.go` 重命名为 `grpc.go`
- [ ] 运行 import-guard 脚本通过（domain 不依赖 infra / app）
- [ ] `go build ./...` 通过，`golangci-lint run` 通过
- [ ] 所有集成测试仍然通过

## 2. 迁移策略

**先做 `order` 服务作为样板，review 后再复制到 `payment` / `stock` / `kitchen`。**

理由：
- 一次性改四个服务会产生巨大 diff，不可 review
- order 结构最复杂，跑通后其他服务照抄
- 若样板有问题，及时调整规范文档而非返工四次

## 3. order 服务迁移步骤

### Step 1：统一领域模型（删 entity/）

**当前问题**：`internal/order/entity/entity.go` 和 `internal/order/domain/order/order.go` 并存。

**做法**：
1. 阅读两处的字段定义，合并差集
2. 把所有字段/行为搬到 `domain/order/`，按 DDD 拆：
   - `order.go` — 聚合根 `Order`
   - `item.go` — `Item`（值对象 or 实体，取决于是否需要跨聚合引用）
   - `status.go` — `PaymentStatus` 枚举
3. 删除 `internal/order/entity/` 整个目录
4. 全局替换 `entity.Item` → `domain.Item`、`entity.ItemWithQuantity` → `domain.ItemSpec` 等
5. 运行 `goimports -w internal/` 修正 import

**注意**：
- `ItemWithQuantity` 其实是 CQS 中的 command 参数，应当放 `app/command/` 里，不属于 domain
- `Item` 是否需要 ID？若只是值对象则简化

**关键文件**：
- 待删：`internal/order/entity/entity.go`
- 修改：`internal/order/domain/order/order.go`
- 新增：`internal/order/domain/order/item.go`、`status.go`

---

### Step 2：移除 domain 对 Stripe 的依赖

**当前问题**：`internal/order/domain/order/order.go:8` 导入 `github.com/stripe/stripe-go/v80`。

**做法**：
1. 检查 Stripe 类型在 Order 里出现在哪些字段：
   - 可能是 `PaidURL string`？那改为纯 string 即可
   - 可能是 `stripe.CheckoutSession`？那根本不该在 domain 里
2. 在 `internal/order/app/` 定义接口：
   ```go
   // internal/order/app/gateway.go
   type PaymentGateway interface {
       CreateCheckoutSession(ctx context.Context, order *domain.Order) (redirectURL string, err error)
   }
   ```
3. `application.Commands` 依赖 `PaymentGateway`
4. 在 `internal/order/infrastructure/payment/stripe_gateway.go` 实现它
5. `main.go` 注入实例

**验收**：`go list -deps ./internal/order/domain/... | grep stripe` 结果为空。

---

### Step 3：合并 adapters/ 与 infrastructure/

**当前问题**：
- `internal/order/adapters/order_mongo_repository.go`
- `internal/order/adapters/order_inmem_repository.go`
- `internal/order/adapters/grpc/stock_grpc.go`
- `internal/order/infrastructure/consumer/consumer.go`

应统一到 `infrastructure/`。

**做法**：
1. 创建新目录：
   ```
   internal/order/infrastructure/
   ├── persistence/
   │   ├── mongo_repository.go
   │   ├── mongo_mapper.go
   │   └── inmem_repository.go
   ├── messaging/
   │   ├── consumer.go
   │   └── publisher.go
   └── grpc_client/
       └── stock_client.go
   ```
2. 移动文件并更新 package 名：
   - `adapters/order_mongo_repository.go` → `infrastructure/persistence/mongo_repository.go`，`package adapters` → `package persistence`
   - `adapters/order_inmem_repository.go` → `infrastructure/persistence/inmem_repository.go`
   - `adapters/grpc/stock_grpc.go` → `infrastructure/grpc_client/stock_client.go`
   - `infrastructure/consumer/consumer.go` → `infrastructure/messaging/consumer.go`
3. 全局更新 import 路径
4. 删除空的 `internal/order/adapters/` 目录

---

### Step 4：删除伪 convertor/

**当前问题**：`internal/order/convertor/convertor.go` 做 domain ↔ entity 的转换。既然 entity 被删，convertor 就没意义了。

**做法**：
1. 分析 convertor 里每个函数：
   - domain → dto：移到 `app/dto/` 或 `ports/` 内
   - domain → bson：移到 `infrastructure/persistence/mongo_mapper.go`
   - domain → pb：移到 `ports/grpc.go` 内（或单独 `ports/grpc_mapper.go`）
2. 删除 `internal/order/convertor/`
3. 删除 `facade.go` 和 `convertor.go`

**验收**：`find internal/ -name convertor -type d` 为空。

---

### Step 5：Application 层清理

**当前问题**：
- `app/command/create_order.go:92` 直接写 MQ header 注入
- `app/command/create_order.go:66` 每次 `QueueDeclare`

**做法**：
1. 把 MQ 相关逻辑抽到 `infrastructure/messaging/publisher.go`：
   ```go
   type EventPublisher interface {
       Publish(ctx context.Context, evt domain.Event) error
   }
   ```
2. Application 只调用 `eventPublisher.Publish(ctx, domain.OrderCreated{...})`
3. `QueueDeclare` 移到 publisher 构造器内（或 main 启动时一次）

---

### Step 6：Ports 层瘦身

**当前问题**：`internal/order/ports/grpc.go` 有业务逻辑。

**做法**：
1. 检查 ports/grpc.go 里每个函数：
   - 构造请求 / 解析响应 / 错误码映射：**保留**
   - 业务判断 / 数据加工：**移到 app/**
2. 确保 ports 方法主体就三步：parse → call app → translate error

---

### Step 7：`gprc.go` → `grpc.go`

**文件**：`internal/common/server/gprc.go`

**做法**：
```bash
git mv internal/common/server/gprc.go internal/common/server/grpc.go
```

更新调用方（若有）。

---

### Step 8：service/application.go 清理

**当前问题**：`internal/order/service/application.go`、`stock/service/application.go`、`payment/service/application.go` 都是旧的 wiring 代码，与 `app/app.go` 冗余。

**做法**：
1. 把 wiring 逻辑整合到 `app/app.go` 的构造函数，或者移到 `main.go` 内的 `wireApp()`
2. 删除 `internal/*/service/` 目录

## 4. 复制到其他服务

order 走通后，对 payment / stock / kitchen 执行相同改造。差异点：

- **stock**：数据库是 MySQL 不是 Mongo
  - `infrastructure/persistence/mysql_repository.go`
  - 注意 `stock_mysql_repository.go:71` 的影子变量在 Phase 1 已修
  - 可能保留 `builder/stock.go`（SQL builder），移到 `infrastructure/persistence/builder/`
- **payment**：额外有 `processor/stripe.go`，迁到 `infrastructure/processor/`
- **kitchen**：已经相对干净，主要是 consumer 规范化

## 5. Import Guard 脚本

新增 `scripts/check-deps.sh`：

```bash
#!/bin/bash
set -e
# domain 不能依赖 infra/app/ports
if go list -deps ./internal/order/domain/... | grep -E 'internal/order/(app|infrastructure|ports)'; then
    echo "ERROR: domain layer depends on outer layer"
    exit 1
fi
# domain 不能依赖具体 SDK
if go list -deps ./internal/order/domain/... | grep -E 'stripe|mongo|amqp|gin'; then
    echo "ERROR: domain layer depends on concrete SDK"
    exit 1
fi
echo "OK: architecture checks passed"
```

加入 `Makefile`：
```makefile
.PHONY: check-arch
check-arch:
    @./scripts/check-deps.sh
```

## 6. 迁移期的兼容策略

因为这次是大规模目录调整，**每个 Step 都应该独立可编译**：
- Step 1 完成后：entity 已删，所有引用已更新，可 build
- Step 2 完成后：domain 已脱离 Stripe，可 build
- ...依此类推

**每个 Step 一个 commit**，方便 review 与回滚。

## 7. 风险

| 风险 | 缓解 |
|------|------|
| 目录移动后大量 import 失败 | 用 `goimports -w` + IDE 批量重构；每 Step 一个 commit |
| domain 字段合并时丢字段 | 合并前用 `go doc ./internal/order/entity` 打印结构，对比 |
| 删除 convertor 后隐式依赖断裂 | 所有 convertor 函数迁移后立即测试链路 |
| 样板与其他服务差异过大 | 样板完成后写 `docs/TEMPLATE.md`（仅为 Phase 2 内部指南） |
