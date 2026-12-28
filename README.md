# Domour Drive (blackhole)

Domour Drive (`blackhole`) is a lightweight NAS **Cosmos-Star Sidecar plugin** (`rw.qtopie.cosmos.blackhole`) written in Go, optimized for RISC-V architectures (such as SpacemiT K1 / Milk-V Jupiter) and resource-constrained devices.

> Note: Standalone `blackhole-server` / systemd deployment has been retired. Blackhole is supported exclusively as a Cosmos-Star Sidecar plugin (`cmd/cosmos-star-plugin`).

## Key Features

- **Multi-Protocol File Sharing**: Integrated WebDAV, SMB3 (port 445), NetBIOS (UDP 137/138, TCP 139), and NFSv4 (port 2049) support for native mounting across macOS, Windows, Linux, iOS, and Android.
- **Encrypted Safe Folder (Vault)**: AES-256-GCM authenticated encryption paired with PBKDF2 key derivation for secure, zero-knowledge file vaulting (zero plaintext exposure on disk).
- **Source-Declared Privacy Sensitivity (`SPEC-BH-PRIV-001`)**: Emits `X-Cosmos-Sensitivity` (`S0`–`S3`) on every response and enforces `X-Cosmos-Model-Clearance` pre-flight checks (`403 Forbidden` before disk reads when clearance is insufficient).
- **Web Interface**: Automatic, responsive dark-mode HTML directory renderer when accessing via standard web browsers.
- **System Monitoring**: Real-time disk capacity, total/free space, and usage percentage API.

## REST API Overview

Base URL: `http://<node-ip>:50056` (Basic Authentication required)

| Endpoint | Method | Description |
| :--- | :--- | :--- |
| `/api/sysinfo` | `GET` | Retrieve disk capacity, free space, and usage metrics |
| `/api/upload` | `POST` | Upload files via Form Multipart or Direct Stream to NAS storage |
| `/api/vault/upload` | `POST` | Encrypt and save files to the Vault (`X-Vault-Password` header required) |
| `/api/vault/download` | `GET` | Decrypt and read files from the Vault (`X-Vault-Password` header required) |
| `/shared/*` | `ANY` | WebDAV mount endpoint / Browser directory viewer |

## Build & Deployment (Sidecar Plugin)

### Local Build

```bash
CGO_ENABLED=0 go build -o bin/blackhole-plugin ./cmd/cosmos-star-plugin
```

### Cross-Compile for SpacemiT K1 (RISC-V 64)

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=riscv64 go build -o bin/blackhole-plugin-riscv64 ./cmd/cosmos-star-plugin
```

### Deploy to SpacemiT K1

```bash
bash scripts/deploy-k1.sh <spacemit-k1-ip>
```
