# gorder-v2 目标 DDD 架构规范

> 版本：v1.0 ｜ 适用范围：本项目所有微服务（order / payment / stock / kitchen）

本文定义 gorder-v2 改造后的目标目录结构、分层契约、依赖规则。**Phase 2 完成后所有服务必须符合本规范。**

## 1. 分层模型

采用经典 DDD + Clean Architecture 四层：

```
ports (入口适配器) ──▶ application (用例编排) ──▶ domain (领域模型)
                                    ▲
                                    │
                          infrastructure (出口适配器)
```

**依赖方向（单向）**：
```
ports         ───▶ application ───▶ domain
infrastructure ──▶ application ───▶ domain
```

- `domain` 不依赖任何其他层（零外部依赖，除标准库）
- `application` 依赖 `domain`，**通过接口**使用 `infrastructure`
- `ports` 依赖 `application`
- `infrastructure` 依赖 `domain`（实现其定义的接口）

**禁止反向依赖**。违反即架构失败。

## 2. 目标目录结构（以 order 服务为例）

```
internal/order/
├── main.go                          # 启动入口：配置加载、DI wiring、signal handling
├── app/                             # application layer
│   ├── app.go                       # Application 结构体，聚合所有 command/query
│   ├── command/                     # Write-side use cases
│   │   ├── create_order.go
│   │   └── update_order.go
│   ├── query/                       # Read-side use cases
│   │   └── get_customer_order.go
│   └── dto/                         # 跨层数据传输对象（内部用）
│       └── order.go
├── domain/                          # domain layer（纯粹、零框架依赖）
│   └── order/
│       ├── order.go                 # 聚合根
│       ├── item.go                  # 值对象 / 实体
│       ├── status.go                # 领域枚举（PaymentStatus、OrderStatus）
│       ├── events.go                # 领域事件
│       ├── errors.go                # 领域错误
│       └── repository.go            # 仓储 interface（由 infra 实现）
├── ports/                           # 入口适配器（仅协议转换）
│   ├── http.go                      # HTTP handler
│   ├── grpc.go                      # gRPC handler
│   ├── openapi_api.gen.go           # 自动生成
│   └── openapi_types.gen.go         # 自动生成
└── infrastructure/                  # 出口适配器（实现 domain 接口）
    ├── persistence/
    │   ├── mongo_repository.go
    │   ├── mongo_mapper.go          # domain ↔ BSON
    │   └── inmem_repository.go      # 测试用
    ├── messaging/
    │   ├── consumer.go              # RabbitMQ consumer
    │   └── publisher.go             # 事件发布
    └── grpc_client/
        └── stock_client.go          # 调用 stock 服务的 gRPC 客户端
```

### 关键删除项（相对当前代码）

| 旧路径 | 处置 |
|-------|------|
| `internal/order/entity/` | **删除**，合并进 `domain/order/` |
| `internal/order/adapters/` | **删除**，内容迁到 `infrastructure/persistence|grpc_client` |
| `internal/order/convertor/` | **删除**，mapper 就在 persistence 包内 |
| `internal/order/service/application.go` | **删除**，application wiring 整到 `app/app.go` + `main.go` |
| `internal/order/http.go` | **迁移**到 `ports/http.go` |

## 3. 各层契约

### 3.1 Domain 层

**允许**：
- 定义聚合根（Aggregate Root）、实体（Entity）、值对象（Value Object）
- 定义领域事件（Domain Event）
- 定义仓储接口（Repository interface）
- 定义领域错误（Domain Error）
- 只依赖标准库和纯领域工具（如 `github.com/google/uuid`）

**禁止**：
- 导入任何 web / db / mq / rpc 框架（gin、mongo、amqp、grpc、stripe…）
- 导入 infrastructure、application、ports
- 读取配置、日志、metrics
- 包内包含 `_test.go` 之外的 I/O

**示例**：
```go
// internal/order/domain/order/order.go
package order

type Order struct {
    id         string
    customerID string
    status     Status
    paidURL    string  // 值对象，不是 *stripe.Session
    items      []Item
}

type Repository interface {
    Get(ctx context.Context, id, customerID string) (*Order, error)
    Create(ctx context.Context, o *Order) (*Order, error)
    Update(ctx context.Context, o *Order, updateFn func(*Order) (*Order, error)) error
}
```

### 3.2 Application 层

**允许**：
- 接收 use case 输入（Command/Query）
- 调用 domain、repository interface、外部 port（`PaymentGateway`、`StockClient` 等）
- 发布 domain event（通过 EventBus interface）
- 编排事务边界

**禁止**：
- 直接使用 mongo/amqp/stripe 类具体实现
- 决定 HTTP 状态码、gRPC code（那是 ports 的职责）
- 操作 MQ header / 构造 protobuf 消息（那是 infrastructure 的职责）

**形态**：Command-Query Separation（CQS）

```go
// internal/order/app/command/create_order.go
type CreateOrder struct {
    CustomerID string
    Items      []domain.ItemSpec
}

type CreateOrderResult struct {
    OrderID    string
    RedirectURL string
}

type CreateOrderHandler decorator.CommandHandler[CreateOrder, *CreateOrderResult]

type createOrderHandler struct {
    orderRepo  domain.Repository
    stockCli   StockClient       // interface, impl in infra
    eventBus   EventBus          // interface, impl in infra
}

func (h createOrderHandler) Handle(ctx context.Context, cmd CreateOrder) (*CreateOrderResult, error) {
    // 纯业务编排，无任何具体 SDK
}
```

### 3.3 Ports 层

**允许**：
- HTTP/gRPC handler
- 请求解析、参数校验
- 调用 application command/query handler
- 将 application 返回的 result / error 映射成 HTTP status / gRPC code

**禁止**：
- 包含业务逻辑（业务放 app/domain）
- 直接调用 infrastructure
- 直接使用 domain 类型作为 wire 格式（应在 ports 做 DTO 映射）

### 3.4 Infrastructure 层

**允许**：
- 实现 domain 定义的 repository、gateway、publisher 接口
- 连接具体的 mongo、mysql、rabbitmq、stripe、redis、consul
- domain ↔ db model 的 mapper

**禁止**：
- 反向被 domain / application 导入具体类型
- 包含业务决策（只做 I/O 和映射）

## 4. 包级依赖规则（编译期校验）

```
package order/domain        : 允许 import 标准库、github.com/google/uuid
package order/app/...       : 允许 import order/domain、common/decorator
package order/ports         : 允许 import order/app、genproto、openapi-gen
package order/infrastructure: 允许 import order/domain、order/app（仅接口）、第三方 SDK
```

**Phase 3 引入** `github.com/jwilder/dockerize` 或手写 import guard 脚本做校验。

## 5. common 包规范

`internal/common/` 是跨服务共享的基础设施，拆分如下：

```
internal/common/
├── config/            # viper 加载（可被测试覆盖）
├── logging/           # 结构化日志 facade（zerolog or logrus wrapper）
├── tracing/           # OTel wiring
├── metrics/           # Prometheus registry
├── broker/            # RabbitMQ 工厂（返回 *amqp.Connection，不做业务）
├── server/
│   ├── grpc.go        # ← 原 gprc.go 改名
│   └── http.go        # 含 /healthz /readyz
├── middleware/
├── decorator/         # Command/Query 装饰器
├── discovery/         # consul
├── genproto/
└── errors/            # 统一错误类型
```

**common 不是垃圾桶**。当某样东西只有一个服务用，就放服务自己目录。

## 6. 错误处理约定

- Domain 层定义业务错误：`var ErrOrderNotFound = errors.New(...)`
- Application 层：直接 return domain error 或包一层 `fmt.Errorf("create order: %w", err)`
- Ports 层：`errors.Is(err, domain.ErrOrderNotFound)` → 映射 404/NotFound
- Infrastructure 层：把具体 SDK 错误翻译成 domain/common 错误

**禁止**：
- `logrus.Fatal` / `panic` 作为错误处理路径
- 静默吞错（`_ = xxx()`）

## 7. 上下文与超时

- 每个 I/O 操作必须接收 `context.Context` 作为第一个参数
- Consumer 必须从 MQ header 还原 trace ctx，并 `context.WithTimeout(parent, cfg.HandleTimeout)` 包装
- Application 层不设超时，由 ports 注入

## 8. 事件规范

Domain 事件命名：过去时（`OrderCreated`、`PaymentSucceeded`）。

事件发布：
```go
// domain 定义事件
type OrderCreated struct { OrderID string; At time.Time }

// application 编排
h.eventBus.Publish(ctx, order.OrderCreated{...})

// infrastructure 实现 publisher
type rabbitPublisher struct { ch *amqp.Channel }
func (p rabbitPublisher) Publish(ctx, evt) error { /* marshal + publish */ }
```

## 9. 配置规范

- 所有配置统一由 `common/config` 加载
- 优先级：env > `config.yaml` > 内置默认
- 敏感信息（数据库密码、Stripe key）只能从 env 或 K8s secret
- 启动时必须做 config 校验，失败立即退出（这是唯一允许 `log.Fatal` 的场景）

## 10. 测试约定

- Domain 层：纯单元测试，禁止 mock
- Application 层：用 in-mem repo + mock gateway
- Infrastructure 层：集成测试 + testcontainers
- Ports 层：handler 用 httptest / gRPC bufconn

## 11. 参考

- Evans, *Domain-Driven Design* (2003)
- Vernon, *Implementing DDD* (2013)
- Martin, *Clean Architecture* (2017)
- Three Dots Labs, *Wild Workouts* — Go DDD 样例
