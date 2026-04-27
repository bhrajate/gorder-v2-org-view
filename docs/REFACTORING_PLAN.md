# gorder-v2 生产级 DDD 改造方案总览

> 版本：v1.0 ｜ 起草日期：2026-04-25 ｜ 状态：待评审

本项目当前为多模块微服务（`order` / `payment` / `stock` / `kitchen` + `common`），代码形态声称 DDD，但实际上存在"伪 DDD"、致命 bug、生产化缺失等问题。本文档给出从**止血 → 架构收敛 → 生产化 → 健壮性**的完整改造路线图。

## 1. 目标

把 gorder-v2 改造成一个**可以上生产、可演进、可维护**的 DDD 微服务工程：

1. **消除致命 bug**：goroutine 泄漏、进程秒退、panic、Fatal 级联失败等必须清零
2. **落地 DDD 分层**：domain 纯净、application 编排、infrastructure 可替换、ports 仅做协议转换
3. **生产化标配**：Dockerfile、K8s、健康检查、结构化日志、metrics、tracing、优雅停机、配置外置
4. **可靠性保证**：消息可靠投递（outbox）、幂等消费、超时/重试/熔断
5. **可验证**：集成测试覆盖关键链路，CI 可重复运行

## 2. 非目标

以下在本次改造中**不做**：
- 业务功能变更（API 契约若需调整，单独评审）
- 技术栈更换（不换 Go → Rust，不换 MongoDB → Postgres 等）
- 性能大优化（除非为修 bug 顺带产生）

## 3. 范围

| 模块 | 状态 | 备注 |
|------|------|------|
| `order` | 全量改造 | 先作为样板 |
| `payment` | 全量改造 | 照抄 order 样板 |
| `stock` | 全量改造 | 照抄 order 样板；MySQL 部分需单独处理 |
| `kitchen` | 小幅改造 | 已经相对干净，主要补齐生产化 |
| `common` | 全量改造 | 去掉错误的全局状态、拼写错误 (`gprc`)、统一日志/metrics |

## 4. 分阶段路线图

### Phase 1 — 止血（1~2 天）
**不改架构，仅修 P0 bug。** 目标是服务能在 K8s 稳定运行、优雅停机。

交付物：
- 所有 consumer 的 goroutine 泄漏修复
- 三个 main 加上 signal handling 与 shutdown
- broker 初始化由 Fatal 改为 return error
- 生产代码里的 `panic("implement me")` 清零
- 硬编码 URL 迁到配置
- Ack/Nack 错误处理

详见 [PHASE1_HOTFIX.md](./PHASE1_HOTFIX.md)。

### Phase 2 — DDD 结构收敛（3~5 天）
**重构目录、统一领域模型。** 先拿 `order` 做示范，再复制到其他服务。

交付物：
- 删除 `entity/`，领域模型统一到 `domain/`
- 合并 `adapters/` + `infrastructure/` → 统一为 `infrastructure/<persistence|messaging|grpc_client>/`
- `ports/` 只做协议转换（gRPC/HTTP handler 的薄壳）
- `app/` 只做编排，不触碰基础设施细节
- 删除伪 `convertor/` 层
- Domain 去除对 Stripe 的硬依赖 → 抽象 `PaymentGateway` port
- 修正拼写错误：`common/server/gprc.go` → `grpc.go`

详见 [PHASE2_DDD.md](./PHASE2_DDD.md) 和 [ARCHITECTURE.md](./ARCHITECTURE.md)。

### Phase 3 — 生产化（2~3 天）
**交付可部署的镜像与清单。** 补齐可观测性与测试。

交付物：
- 每个服务一份 multi-stage Dockerfile
- `deploy/k8s/` 下的 Deployment / Service / ConfigMap / Secret 模板
- `/healthz` 和 `/readyz` 端点
- 统一结构化日志（带 trace_id、service、env 字段）
- 真正的 Prometheus metrics（删除 `TodoMetrics`）
- OTel tracing 跨 MQ/gRPC 传播
- 关键链路集成测试（testcontainers）
- 根 README 与各服务 README

详见 [PHASE3_PRODUCTION.md](./PHASE3_PRODUCTION.md)。

### Phase 4 — 健壮性（按需）
**可靠性与韧性。** 此阶段可根据线上反馈节奏推进。

交付物：
- Transactional Outbox（数据库写入与消息投递一致性）
- 消费者幂等（基于 message id 的去重表）
- 死信队列（DLQ）与重试策略
- 配置校验、密钥从 env/secret 加载（不再明文 yaml）
- 限流、超时、断路器（可选：`sony/gobreaker` 或 `go-resiliency`）

详见 [PHASE4_RESILIENCE.md](./PHASE4_RESILIENCE.md)。

## 5. 验收总标准

每一 Phase 独立验收，整体完成后应满足：

- [ ] `go build ./...` 通过，无 warning
- [ ] `golangci-lint run` 通过
- [ ] 单元测试覆盖 ≥ 60%，关键命令/查询 100%
- [ ] 集成测试覆盖：创建订单 → 扣库存 → 支付 → kitchen 消费的完整链路
- [ ] 每个服务在 K8s 中可优雅停机（SIGTERM 下 30s 内完成）
- [ ] 任一服务 crash 不影响其他服务启动
- [ ] `docker compose up` 可一键本地起全栈
- [ ] README 完整，新成员能在 30 分钟内跑通

## 6. 风险与缓解

| 风险 | 影响 | 缓解 |
|------|------|------|
| 大规模重构产生回归 | 功能损坏 | 分 Phase 小步提交；每步后跑集成测试 |
| Phase 2 目录迁移引发编译地狱 | 阻塞进度 | 先以 `order` 为样板单独完成并验证，再复制到其他服务 |
| API 契约若需调整 | 影响调用方 | 保持 proto/OpenAPI 签名不变；仅调整内部结构 |
| 新增依赖引入安全问题 | 供应链风险 | 每个新依赖需经过评审；记录在 `docs/DEPENDENCIES.md`（后续） |

## 7. 约束与原则

- **分阶段提交**：每个 Phase 一个或多个 PR，不允许一把梭
- **兼容性**：对外 API/proto 保持不变（除非单独评审）
- **依赖最小化**：新增依赖须有明确理由
- **文档同步**：代码改动必须同步更新 `docs/` 相关文档
- **不破坏 Git 历史**：所有提交都是前向兼容的重构

## 8. 文档索引

| 文档 | 内容 |
|------|------|
| [AUDIT.md](./AUDIT.md) | 完整问题清单（按模块 + 严重程度） |
| [ARCHITECTURE.md](./ARCHITECTURE.md) | 目标 DDD 架构、目录结构、分层契约 |
| [PHASE1_HOTFIX.md](./PHASE1_HOTFIX.md) | Phase 1：止血 bug 清单与修复指引 |
| [PHASE2_DDD.md](./PHASE2_DDD.md) | Phase 2：DDD 结构收敛迁移步骤 |
| [PHASE3_PRODUCTION.md](./PHASE3_PRODUCTION.md) | Phase 3：生产化（Docker/K8s/可观测/测试） |
| [PHASE4_RESILIENCE.md](./PHASE4_RESILIENCE.md) | Phase 4：Outbox/幂等/限流/熔断 |
