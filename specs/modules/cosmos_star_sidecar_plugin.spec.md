# Module Spec: Blackhole gRPC Sidecar Plugin (`ext.nas.blackhole`)

- **Spec ID:** `SPEC-BLACKHOLE-SIDECAR-001` ~ `SPEC-BLACKHOLE-SIDECAR-003`
- **Status:** Approved (Spec-First Gate)
- **Target Component:** `../blackhole/cmd/cosmos-star-plugin`
- **Plugin ID:** `ext.nas.blackhole`

---

## 1. Overview

将 Blackhole NAS 服务从独立仓库的单纯 Daemon 及 `cosmos-star/cmd/plugins/blackhole` 外部客户端封装迁移为 `../blackhole/cmd/cosmos-star-plugin` 标准 HashiCorp `go-plugin` gRPC Sidecar 插件，同时移除 `cosmos-star/cmd/plugins/blackhole/` 冗余入口。

---

## 2. Behavioral Contracts

1. **`SPEC-BLACKHOLE-SIDECAR-001` (gRPC Sidecar 握手与能力声明)**：
   - 入口 `cmd/cosmos-star-plugin/main.go` 调用 `pluginsdk.Serve(&blackholeSidecarPlugin{})`。
   - `Capabilities()` 返回 `[]string{pluginsdk.CapabilityLifecycle}`；`ModuleIDs()` 返回 `[]string{"ext.nas.blackhole"}`。
2. **`SPEC-BLACKHOLE-SIDECAR-002` (服务生命周期托管)**：
   - `Provision(ctx, id, config)` 加载 `config.LoadConfig()` 并覆盖 JSON 中传入的 `share_dir`、`port`、`enable_smb`、`enable_nfs` 等字段。
   - `Start(ctx, id)` 确保 `ShareDir` 存在，并启动 HTTP/WebDAV 服务及可选的 SMB/NFS/ZeroConf 服务。
   - `Stop(ctx, id)` 优雅关闭 HTTP、SMB、NFS 及 mDNS 服务句柄。
3. **`SPEC-BLACKHOLE-SIDECAR-003` (Dispatch 动作与 devtool 验证)**：
   - `Dispatch` 支持 `get_nas_endpoints`、`status` / `health`，对未知操作返回明确错误且不崩溃。
   - 通过 `cosmos-cli plugin inspect` 与 `cosmos-cli plugin doctor` 验证。

---

## 3. Acceptance Criteria (BDD)

#### Scenario 1: [SPEC-BLACKHOLE-SIDECAR-001] 生命周期与 Dispatch 契约
- **Given** `blackholeSidecarPlugin` 使用临时 `share_dir` 与随机/可用端口配置
- **When** 依次执行 `Provision`、`Start`、`Dispatch("get_nas_endpoints")`、`Stop`
- **Then** 服务正常启动、返回 NFS/SMB/WebDAV 端点 JSON、并在 `Stop` 后优雅退出
- **Mapped Test:** `cmd/cosmos-star-plugin/main_test.go:TestBlackholeSidecarLifecycle`
