# Module Spec: Blackhole Sidecar 本地配置文件兜底 (`SPEC-BH-LOCALCFG-001`)

- **Feature ID:** `blackhole.sidecar.local-config`
- **Module ID:** `rw.qtopie.cosmos.blackhole`
- **Status:** Approved

## 1. Overview
当 `cosmos-star` 宿主在 `Provision` 阶段未下发模块配置（传入空字节或 `"null"`）时，Blackhole Sidecar 插件从自身可执行文件所在目录下的 `config.json` 读取配置，避免回退至相对路径 `./nas_share` 导致服务错误目录。

## 2. Contract (`SPEC-BH-LOCALCFG-001`)
- **配置文件路径：** `<filepath.Dir(os.Executable())>/config.json`。
- **Schema：** 与 `sidecarConfig` 一致（`share_dir`, `public_dir`, `album_dir`, `books_dir`, `port`, `username`, `password`, `enable_smb`, `smb_port`, `enable_nfs`, `nfs_port`, `nfs_allowed_ips`, `enable_mdns`）。
- **优先级（由高到低）：**
  1. 宿主 `Provision` 传入的非空/非 `null` `configJSON`
  2. 可执行文件同目录的 `config.json`
  3. `BLACKHOLE_*` 环境变量
  4. 内置默认值
- **凭据策略：** 用户名与密码若未在配置中显式指定，仍优先从 Dapr `cosmos-secrets` SecretStore 加载（`c:blackhole_user` / `c:blackhole_password`）。
- **错误处理：**
  - `config.json` 不存在时静默跳过，沿用环境变量与默认值。
  - `config.json` 读取失败或 JSON 解析失败时，`Provision` 必须返回错误。
- **日志：** 使用 `log/slog` 记录实际生效的配置来源（host / local file / defaults）。
