# Module Spec: NetBIOS 局域网服务发现与 SMB1/SMB2 协议兼容规范 (NetBIOS & SMB1 Compat)

- **Spec ID:** `SPEC-SMB-COMPAT-001` ~ `SPEC-SMB-COMPAT-004`
- **Status:** Draft (Awaiting Approval)
- **Primary Package:** `github.com/qtopie/blackhole/internal/netbios`, `github.com/qtopie/blackhole/internal/smb`

---

## 1. Overview
本规范定义了 Blackhole NAS 服务端对 NetBIOS Name Service (UDP 137) 局域网广播发现，以及对 SMB1 (CIFS) 握手与基础文件转存指令集的支持。
使米家智能摄像机（以及老旧 Windows/Linux 客户端）能够在无任何第三方守护进程（如 Samba/nmbd）的情况下，通过局域网自动扫描发现 Blackhole NAS，并顺利建立 SMB 存储连接、完成录像视频文件的目录创建与分片写入。

---

## 2. Behavioral Contracts (核心契约)

### 2.1 `SPEC-SMB-COMPAT-001`: NetBIOS Name Service (NBNS) UDP 137 广播响应器
- **监听端口**: UDP `0.0.0.0:137`
- **报文契约 (RFC 1002 §4.2.12)**:
  - 监听所有入站 UDP 报文，过滤 `Question Count == 1` 且 `Question Type == 0x0020 (NB)`、`Question Class == 0x0001 (IN)` 的请求；
  - 针对以下条件触发 **Positive Name Query Response**:
    1. 查询名称解码后匹配本机大写主机名（例如 `SPACEMIT-K1`、`MILKV-JUPITER`、`DOMOUR-COPILOT-8758` 等）；
    2. 查询名称解码后匹配通配符 `*` 或 `CKAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA`；
    3. 查询名称解码后匹配通用别名 `BLACKHOLE` 或 `DOMOUR-NAS`。
  - **响应报文格式**:
    - `Transaction ID`: 保持与请求一致；
    - `Flags`: `0x8500` (Response, Opcode=Query, Authoritative, Recursion Desired)；
    - `Question Count`: 0；`Answer Count`: 1；
    - `Answer Name`: 回传请求查询的原始 NetBIOS 编码串；
    - `Type`: `0x0020`；`Class`: `0x0001`；`TTL`: 300 秒；
    - `RData Length`: 6 字节；
    - `NB Flags`: `0x0000` (Unique Name, B-node)；
    - `IP Address`: 4 字节局域网首选 IPv4 地址。

### 2.2 `SPEC-SMB-COMPAT-002`: SMB1 Negotiate 方言协商与无缝升级
- **监听端口**: TCP `:445`
- **首包自识别契约**:
  - 读取 4 字节 NetBIOS Session Header (`0x00` + 3 字节长度)；
  - 检查载荷首 4 字节：
    - 若为 `0xFE 'S' 'M' 'B'`：分发至既有 SMB2/3 处理流程；
    - 若为 `0xFF 'S' 'M' 'B'`：进入 SMB1 协议流水线。
- **SMB1 协商报文 (`SMB_COM_NEGOTIATE` 0x72)**:
  - 解析 Dialects 列表；
  - **分支 A (支持 SMB2 升级)**:
    - 若列表包含 `"SMB 2.002"` 或 `"SMB 2.???"`，返回 SMB1 Negotiate Response，将选定方言索引指向 SMB2 标识项（WordCount=1, DialectIndex=N）；
    - 客户端紧随其后发送标准 SMB2 Negotiate Request，连接无缝切入 SMB2.1 管道。
  - **分支 B (纯 SMB1 客户端，如仅提供 `"NT LM 0.12"`)**:
    - 返回标准 NT LM 0.12 协商响应（WordCount=17, SecurityMode=0x03, Capabilities=0x8000e3fd, MaxBufferSize=65535, SessionKey=0）。

### 2.3 `SPEC-SMB-COMPAT-003`: 纯 SMB1 核心操作状态机
针对仅支持 SMB1 的摄像机固件，提供自包含的核心状态机：
1. **`SMB_COM_SESSION_SETUP_ANDX` (0x73)**:
   - 接受任意 Guest 或用户名鉴权，分配会话标识 `UID = 1`，返回 `STATUS_SUCCESS`。
2. **`SMB_COM_TREE_CONNECT_ANDX` (0x75)**:
   - 接受连接至 `\\HOST\share` 或 `\\HOST\ipc$`，分配 `TID = 1`，返回 `STATUS_SUCCESS`。
3. **`SMB_COM_TRANSACTION2` (0x32)**:
   - 支持 `TRANS2_QUERY_PATH_INFO` (0x05) 与 `TRANS2_FIND_FIRST2` (0x01)，支持摄像机探测目录与时间戳。
4. **`SMB_COM_NT_CREATE_ANDX` (0xA2)**:
   - 支持在共享目录下递归创建和打开监控目录及分片文件（例如 `xiaomi_camera_videos/` 路径），分配分配句柄 `FID`。
5. **`SMB_COM_WRITE_ANDX` (0x2F)**:
   - 接收摄像机上传的监控视频分片并持久化落盘，回送已写字节数。
6. **`SMB_COM_CLOSE` (0x04)**:
   - 关闭 `FID` 句柄，同步落盘刷写。

### 2.4 `SPEC-SMB-COMPAT-004`: 运行态容错与双实例互斥
- NetBIOS 服务（UDP 137）若在极少数已有 Samba 系统上遇到端口冲突（`EADDRINUSE`），应记录警告日志并优雅降级，不中断主 WebDAV / SMB 服务运行；
- 当 SMB2 客户端发送数据时，零性能回退，纯内存零拷贝分流。
