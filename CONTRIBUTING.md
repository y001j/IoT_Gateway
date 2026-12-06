# Contributing to IoT Gateway

感谢您对 IoT Gateway 项目的关注！我们欢迎各种形式的贡献，无论是代码、文档、bug报告还是功能建议。

## 📄 贡献授权

本项目采用 AGPL-3.0 与商业授权的双重授权（见 [LICENSING.md](LICENSING.md)）。提交贡献（Pull Request、补丁等）即表示：

1. 你有权提交这些内容（原创，或来源的许可证允许这样提交；受雇完成的内容已获得雇主许可）。
2. 你保留自己的版权，同时授予项目维护者一项永久、全球范围、免费、不可撤销、可再许可的权利，使其可以按 AGPL-3.0 **以及商业授权**等条款使用、修改和分发这些贡献，并包含实施这些贡献所必需的专利许可。

请在 Pull Request 描述中写明“我同意贡献授权条款”。不同意的贡献无法合并。

修改 `pkg/` 下的导出符号前请先阅读 [docs/extending.md](docs/extending.md) 的兼容性约定：它们是外部模块依赖的接口，破坏性修改只在大版本进行。

## 📋 如何贡献

### 🐛 报告 Bug

如果您发现了 bug，请通过以下步骤报告：

1. 检查 [Issues](https://github.com/y001j/IoT_Gateway/issues) 中是否已经有相同的问题
2. 如果没有，请创建新的 issue 并包含以下信息：
   - 清晰的问题描述
   - 重现步骤
   - 期望的结果
   - 实际的结果
   - 系统环境信息（操作系统、Go版本、Node.js版本等）
   - 相关的日志或截图

### 💡 建议新功能

我们欢迎新功能建议！请：

1. 检查是否已有类似建议
2. 创建 Feature Request issue
3. 详细描述功能需求和使用场景
4. 如果可能，请提供设计方案或代码示例

### 🔧 代码贡献

#### 开发环境设置

1. **Fork 项目**
```bash
git clone https://github.com/YOUR_USERNAME/IoT_Gateway.git
cd IoT_Gateway
```

2. **设置开发环境**
```bash
# 安装 Go 依赖
go mod download

# 安装前端依赖
cd web/frontend
npm install
cd ../..
```

3. **创建分支**
```bash
git checkout -b feature/your-feature-name
# 或
git checkout -b fix/issue-number
```

#### 代码规范

##### Go 代码规范
- 遵循 [Go Code Review Comments](https://github.com/golang/go/wiki/CodeReviewComments)
- 代码注释、日志和文档以中文为主
- 添加必要的单元测试；测试不能依赖外部服务（需要 NATS 时用 `internal/testutil.StartNATS(t)` 启动随机端口的内嵌服务器）
- CI 的 gosec 安全扫描要求 0 个问题：错误要处理或显式 `_ =` 忽略，确认安全的情况用 `// #nosec Gxxx -- 理由` 标注
- 32 位 ARM 上被 `sync/atomic` 访问的 64 位字段要对齐（优先用 `atomic.Int64`），见 [ARM 部署](docs/arm_deployment.md)
- 更多约定见 [CLAUDE.md](CLAUDE.md)

```bash
gofmt -s -l .          # 输出必须为空（gofmt -s -w . 自动修复）
go vet ./...
go test -race ./...
```

##### TypeScript/React 代码规范
- 遵循项目的 ESLint 配置
- 使用 TypeScript 类型定义
- 组件使用函数式组件和 Hooks
- 遵循 React 最佳实践

```bash
cd web/frontend

# 代码检查
npm run lint

# 自动修复
npm run lint:fix

# 类型检查
npx tsc --noEmit --skipLibCheck

# 测试（src/utils 下的纯函数，新增文件需加入 scripts/run-unit-tests.mjs 的 TEST_SOURCES）
npm test
```

#### 提交规范

使用 [Conventional Commits](https://www.conventionalcommits.org/) 格式：

```
<type>[optional scope]: <description>

[optional body]

[optional footer(s)]
```

**类型 (Type):**
- `feat`: 新功能
- `fix`: Bug 修复
- `docs`: 文档更新
- `style`: 代码格式修改（不影响代码逻辑）
- `refactor`: 代码重构
- `perf`: 性能优化
- `test`: 测试相关
- `chore`: 其他修改

**示例:**
```bash
feat(rules): add support for complex data type aggregation
fix(frontend): resolve styled-jsx compilation error
docs: update API documentation for new endpoints
```

#### Pull Request 流程

1. **确保代码质量**
   - 所有测试通过
   - 代码已格式化
   - 没有 linting 错误
   - 添加了必要的测试

2. **更新文档**
   - 接口、配置项或行为变更时更新 `docs/` 下对应的文档（目录见 [docs/README.md](docs/README.md)）
   - 文档中的 ```json 规则示例会被测试校验，说明性片段用 ```jsonc

3. **创建 Pull Request**
   - 提供清晰的标题和描述
   - 链接相关的 issue
   - 添加截图（如果是 UI 变更）
   - 填写 PR 模板

4. **代码审查**
   - 耐心等待代码审查
   - 根据反馈及时修改
   - 保持讨论的专业性和建设性

### 📝 文档贡献

文档改进包括：
- 修复错别字
- 改进现有文档
- 添加示例
- 翻译文档

### 🧪 测试

#### 测试类型

1. **单元测试**
```bash
# 运行所有单元测试
go test ./...

# 运行特定包的测试
go test ./internal/rules/...

# 生成覆盖率报告
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out
```

2. **端到端测试**
`internal/core` 的 `TestRuntimeEndToEnd` 用仓库中的真实配置启动整个网关；`TestRepoConfigAdaptersInit`、`TestRepoRuleFilesAreValid` 校验仓库中的配置和示例规则。它们包含在 `go test ./...` 中。

```bash
# 热路径基准测试
go test -run XXX -bench . ./internal/rules/ ./internal/model/
# 端到端压测
go run ./cmd/tools/benchmark -duration 20s -rules 10
```

3. **前端测试**
```bash
cd web/frontend
npm test
```

#### 测试要求

- 新功能必须包含单元测试
- 修复 bug 时补充能复现该 bug 的测试
- 不可达的死代码直接删除（`deadcode -test ./...`），不要为它补测试
- 性能敏感的代码应包含基准测试

## 📦 发布流程

### 版本号规范

使用 [Semantic Versioning](https://semver.org/):
- `MAJOR.MINOR.PATCH`
- `MAJOR`: 不兼容的 API 变更
- `MINOR`: 向后兼容的功能新增
- `PATCH`: 向后兼容的 bug 修复

### 发布检查清单

- [ ] 所有测试通过
- [ ] 文档已更新
- [ ] 已写好 release 说明（行为变化单独列出）
- [ ] 版本号已更新
- [ ] 性能测试通过
- [ ] 安全扫描通过

## 🏷️ Issue 和 PR 标签

### Issue 标签
- `bug`: Bug 报告
- `enhancement`: 功能增强
- `feature`: 新功能
- `documentation`: 文档相关
- `question`: 问题咨询
- `help wanted`: 需要帮助
- `good first issue`: 适合新贡献者

### PR 标签
- `ready for review`: 准备审查
- `work in progress`: 开发中
- `needs tests`: 需要测试
- `needs documentation`: 需要文档

## 💬 沟通渠道

- **GitHub Issues**: Bug 报告和功能请求
- **GitHub Discussions**: 一般讨论和问答
- **Pull Requests**: 代码审查和讨论

## 🎯 贡献者指南

### 首次贡献者

如果您是首次贡献者，建议从以下开始：
- 标记为 `good first issue` 的问题
- 文档改进
- 单元测试补充
- 代码注释完善

### 核心贡献者

对于活跃的贡献者，我们可能邀请您成为项目维护者，参与：
- 代码审查
- 发布管理
- 架构决策
- 社区管理

## 📜 行为准则

请遵循我们的行为准则：
- 尊重所有参与者
- 保持专业和建设性的讨论
- 欢迎新贡献者
- 专注于技术问题
- 避免人身攻击或歧视

## ❓ 常见问题

### Q: 我应该从哪里开始？
A: 查看标记为 `good first issue` 的问题，或者帮助改进文档。

### Q: 我的 PR 多久会被审查？
A: 通常在 3-5 个工作日内。复杂的 PR 可能需要更长时间。

### Q: 如何运行完整的测试套件？
A: 运行 `make test` 或查看 `.github/workflows/` 中的 CI 配置。

### Q: 我可以修改项目架构吗？
A: 大的架构变更请先创建 RFC（Request for Comments）issue 进行讨论。

---

感谢您的贡献！🎉