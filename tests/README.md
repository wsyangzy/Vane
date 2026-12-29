# 测试入口

Go 单元测试跟随被测包放在 `internal/` 与 `cmd/` 下。`tests/integration/` 保留跨模块的代理请求、重试、Token 保留和重复计费回归；监控模块的测试位于 `internal/platform/monitor/`。

前端测试由 `frontend/` 下的 `npm test` 运行。发布说明生成与发布元数据检查位于 `scripts/checks/`。

在仓库根目录使用 PowerShell 运行：

```powershell
# Go 测试需要 frontend/dist/index.html，首次测试先构建前端。
Push-Location frontend
npm run build
Pop-Location

go test ./...
go test -tags desktop -run '^$' ./...
python -B -m unittest discover -s scripts/checks -p "test_*.py"
```

按范围运行：

```powershell
go test ./internal/providers/claude/...
go test ./internal/providers/codex/...
go test ./internal/tracking/...
go test ./tests/integration/...
```

Bash 环境也可运行 `bash scripts/checks/run_tests.sh`。`--unit` 选择 `internal/` 和 `cmd/`，`--integration` 选择跨模块测试，`--verbose` 展示详情。显式指定 `--coverage` 时在 `build/test-reports/` 生成覆盖率报告；`--performance` 在所选包中运行 Go benchmark。默认执行不创建额外报告文件。

`tests/legacy/react_migration_test.js` 保留旧 `internal/web/static/` 迁移检查的历史代码。它依赖已退出当前产品的 Web 目录和旧测试环境，不属于现行 React/Wails 验收入口，也不要求为它安装依赖。历史检查的字符串匹配和旧性能数据不能用于判定当前功能或性能。

新增单元测试应靠近被测包，跨模块回归放在 `tests/integration/`，测试数据由各包的 `testdata/` 管理。使用 `t.TempDir()` 等测试清理机制隔离数据库和文件；错误分支、重试和计费等行为变更需要有实际输入与输出断言。

GitHub CI 当前只启用 Windows x64 的 Go 检查，运行 `go mod verify`、`go vet ./...`、`go test -tags desktop -run '^$' -timeout 2m ./...` 和 `go test -count=1 -timeout 10m ./...`。macOS ARM64 和 Linux x64 的矩阵项保留为注释，Linux 依赖安装与 Xvfb 分支也仍保留，当前没有执行这些平台的 Go 检查。前端先完成 lint、测试与生产资源构建，Go 任务使用同一份资源进行 embed 与资源服务验证。desktop tag 检查只编译桌面包，不执行 UI 交互。

`scripts/checks/` 的发布检查需要 Python；其中的真实脚本行为测试还分别需要 Bash 和 PowerShell 7。GitHub 的 Ubuntu runner 提供这两种 shell。本地缺少相应 shell 时，这部分用例会显示为 skipped。工作流语法使用固定版本的 `actionlint` 检查：`go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.7`。

标签发布复用完整 CI；任一检查失败都会阻止后续发布程序编译和 GitHub Release 发布。

## 请求准入释放回归

Claude 与 Codex 的 `proxy/local_admission_test.go` 通过实际 `Handler.ServeHTTP` 覆盖流式与非流式请求的恢复成功、上游错误和发往上游后的客户端取消，流式取消前还会发送首帧。测试先让路由等待健康探测，确认同一会话另一请求得到 `Pending`，再检查原请求结束后能否重新准入，并通过本地 HTTP 上游确认后续请求实际发送。

```text
go test -count=1 -timeout 60s ./internal/providers/claude/proxy ./internal/providers/codex/proxy -run 'Test(Claude|Codex)HandlerReleasesLocalAdmissionAfterRequestEnds'
```

重新准入的检查会再次制造相同路由不可用状态，并保留 runtime 和配置代次，防止普通健康请求跳过占位分支，或配置替换清空状态后出现假通过。测试里的显式 `ReleaseLocalRequest` 只清理断言通过后由测试自行申请的新占位，原请求的占位必须由被测 handler 释放。

## 架构边界检查

`frontend/scripts/eslint/wails-boundary.js` 在现有 lint 中检查生成绑定的直接导入。仅 `src/services/wails/bindings.js` 可导入 `src/bindings/`，页面与组件通过 `services/wails/` 调用映射。相对路径和现有别名均按目标路径解析，静态导入、重导出与固定字符串动态导入纳入检查。变量拼接的运行时路径不在此静态检查范围内。规则的行为测试随 `npm test` 运行。

`tests/architecture/imports_test.go` 使用 Go parser 读取 `internal/` 下所有 Go 文件，包括不同平台、build tag 和测试文件。当前限制 platform 新增对 app、desktop、provider 和指定业务模块的依赖，以及 provider 对 app、desktop 和另一 provider 的依赖。`providers/chatbridge` 是共享协议适配模块，允许 Claude 与 Codex 使用。

现有两项耦合按文件与导入路径精确保留，继续保留的理由与退出条件写在测试中。`middleware/monitoring.go` 依赖 Claude endpoint manager，`middleware/logging.go` 依赖 tracking。它们的例外不会允许其他文件新增相同依赖。原依赖移除后，测试要求同步删除例外。

```text
go test -count=1 ./tests/architecture
```

`scripts/checks/check_bindings.py` 将 Wails 绑定生成到独立临时目录，与现有生成文件逐个比较，检测缺失、新增和内容变化，只忽略 CRLF/LF 差异。它不覆盖工作区绑定，比较逻辑的行为测试随现有 Python 检查运行。实际调用仍属于绑定生成，应先遵守项目的大范围操作确认要求。

```text
python -B scripts/checks/check_bindings.py
```

## 浏览器组件回归

`frontend/browser/` 在 Vite 的独立测试入口挂载生产渠道向导、表单和凭证分组条，生产构建仍使用原有根入口。测试只在 `onSave` 边界接收参数并模拟一次保存失败，不调用真实 Wails 服务或写入数据库。现有 `channelSetup.test.js` 继续负责保存事务、失败清理和重试的单元回归。

在 `frontend/` 运行 `npm run test:browser`。运行器需要现有 Playwright 安装，不自动安装依赖或浏览器。可用 `--playwright-module <已有安装的 index.mjs 路径>` 复用本机安装，用 `--chrome <可执行文件路径>` 指定 Chrome。Windows 默认使用 `D:/Software/Chrome/App/chrome.exe`。运行器自行启动 Vite 和独立 Chrome profile，结束时关闭自己启动的进程并清理 profile。`--base-url` 和 `--cdp-url` 可复用已有服务与浏览器，复用时只关闭本轮创建的浏览器 context，不关闭共享浏览器。

测试在 1280×800 与 800×600 窗口运行 Claude/Codex 向导，检查必填校验、五步提交、跨步骤草稿、分数倍率输入、长 URL 换行、保存失败后重试、Escape 关闭和关闭后焦点恢复。分组条分别使用 520px 和 320px 宽度，检查单击选择、双击详情、操作回调、32px 行高、长名称、按钮边界与窄卡片横向滚动。截图和结果写入已忽略的 `frontend/browser-artifacts/`，失败时保留截图。

这些检查覆盖浏览器内的生产组件及其提交参数。Wails 宿主、真实数据库事务、WebView2 和实际设备交互仍需要相应集成或桌面验收。浏览器回归当前按需运行，未加入 CI。已有 lint、Node、Python 与 Go 检查继续通过现行 CI 执行。

## 修复复盘与规则维护

重要修复完成后，或每周需要回看重复问题时，先做只读复盘。结果写在本次交付说明或已有 issue 中，无需为每次任务创建额外日志，也无需安排无人值守的修改或发布。

- 用提交、issue 或可复现输入说明问题，以及现有检查遗漏的路径。缺少证据时保留为待验证项。
- 写明新增行为测试和验证结果。高影响问题优先补保护，普通重复问题再判断是否值得沉淀为长期约束。
- 新增规则应记录适用范围、问题依据、执行入口与维护位置。只有需要时才把操作流程提炼为 Skill，避免持续扩充每次都读取的规则文件。
- 检查现有规则是否已被测试覆盖、是否与现行实现冲突，或对应功能是否已删除。删除已失效规则，合并重复约束，将低收益要求降为按需说明。
- 每项存量例外给出退出条件。移除限制时检查原风险是否已由其他测试或结构变化覆盖，并运行相关检查。

复盘只提出改动建议。修改代码、提升约束或发布仍遵循当前任务授权，不自动写入用户记忆或实时配置。
