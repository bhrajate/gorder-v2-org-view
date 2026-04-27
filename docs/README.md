# gorder-v2 改造文档

本目录存放将 gorder-v2 从当前"伪 DDD + 非生产级"形态改造为"生产级 DDD 微服务"的完整方案。

## 阅读顺序

新人建议按以下顺序阅读：

1. **[REFACTORING_PLAN.md](./REFACTORING_PLAN.md)** — 改造总览、目标、四阶段路线图 ← **先读这个**
2. **[AUDIT.md](./AUDIT.md)** — 当前项目的完整问题清单（按严重程度分级）
3. **[ARCHITECTURE.md](./ARCHITECTURE.md)** — 改造后的目标 DDD 架构规范
4. **[PHASE1_HOTFIX.md](./PHASE1_HOTFIX.md)** — Phase 1：止血（1~2 天）
5. **[PHASE2_DDD.md](./PHASE2_DDD.md)** — Phase 2：DDD 结构收敛（3~5 天）
6. **[PHASE3_PRODUCTION.md](./PHASE3_PRODUCTION.md)** — Phase 3：生产化（2~3 天）
7. **[PHASE4_RESILIENCE.md](./PHASE4_RESILIENCE.md)** — Phase 4：健壮性与可靠性（按需）

## 快速索引

| 我想... | 看这个 |
|---------|-------|
| 了解整体方案 | [REFACTORING_PLAN.md](./REFACTORING_PLAN.md) |
| 知道当前有哪些 bug | [AUDIT.md](./AUDIT.md) |
| 知道目标目录结构长啥样 | [ARCHITECTURE.md](./ARCHITECTURE.md) §2 |
| 立刻开始修 P0 bug | [PHASE1_HOTFIX.md](./PHASE1_HOTFIX.md) §2 |
| 理解为什么要删 `entity/` | [PHASE2_DDD.md](./PHASE2_DDD.md) §3-Step1 |
| 写 Dockerfile / K8s 清单 | [PHASE3_PRODUCTION.md](./PHASE3_PRODUCTION.md) §2 |
| 做 Outbox / 幂等 | [PHASE4_RESILIENCE.md](./PHASE4_RESILIENCE.md) §2 |

## 方案状态

| 阶段 | 状态 | 预计工期 |
|------|------|----------|
| Phase 1 止血 | 📝 方案已定稿，待启动 | 1~2 天 |
| Phase 2 DDD 收敛 | 📝 方案已定稿，待启动 | 3~5 天 |
| Phase 3 生产化 | 📝 方案已定稿，待启动 | 2~3 天 |
| Phase 4 健壮性 | 📝 方案已定稿，按需启动 | — |

## 文档维护约定

- 每次代码改动如影响架构/约定，同步修改对应文档
- 文档内 PR 编号仅为建议拆分单位，实际 PR 可合并或拆开
- 文档中写的"当前问题"指改造前的原始形态，改造过程中不需要回头修改
- Phase 完成后，在对应文档头部加 "✅ 已完成 YYYY-MM-DD" 标记
