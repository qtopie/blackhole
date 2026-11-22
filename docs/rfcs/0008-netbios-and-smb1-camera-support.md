# RFC 0008: NetBIOS 局域网服务发现与 SMB1/SMB2 摄像头兼容器 (NetBIOS & SMB1 Compatibility)

## 1. 概述与背景

Domour Drive (`blackhole`) 目前内置了高性能的轻量级 SMB2/SMB3 服务（TCP 445）与 mDNS/Bonjour 服务（UDP 5353）。

然而在小米智能摄像机（米家摄像机）、部分安防监控摄像头及老款 Windows/Linux 客户端的实机接入中，暴露出两个关键兼容性屏障：
1. **服务发现协议不匹配（搜不到 NAS）**：
   米家 App 在“NAS 网络存储 -> 自动扫描”时，依赖的是 **NetBIOS Name Service (NBNS, RFC 1001/1002, UDP 137)** 广播探测局域网内的存储设备。Blackhole 目前仅广播了 Apple 规范的 mDNS（UDP 5353），未监听并响应 UDP 137，导致米家扫描列表中始终无法发现设备。
2. **SMB 握手版本门限（即使填 IP 也连不上）**：
   米家摄像机固件在向 TCP 445 建立连接时，发出的第一个数据包强制为 **SMB1 Negotiate Protocol Request（Magic 为 `0xFF 'S' 'M' 'B'`，Command `0x72`）**。
   Blackhole 当前的连接分发器在首包检查时仅放行 `0xFE 'S' 'M' 'B'`（SMB2/3），对 `0xFF` 报文直接 `return` 掐断 TCP 连接，导致摄像机判定该节点不是可用 NAS。

**本方案目标：**
在 Blackhole 内置轻量级纯 Go 的 **NetBIOS NBNS (UDP 137)** 服务发现响应器，并在 SMB 服务中引入 **SMB1 协商与兼容层**（支持 SMB1 Negotiate -> SMB2 方言升级转接，以及纯 SMB1 `NT LM 0.12` 录像写入支持），实机兼容米家智能摄像机转存存储。

---

## 2. 总体架构与交互流

```mermaid
sequenceDiagram
    autonumber
    participant Cam as 米家摄像机 / 米家 App
    participant NBNS as Blackhole NetBIOS Responder (UDP 137)
    participant SMB as Blackhole SMB Server (TCP 445)
    participant VFS as 本地存储 (ShareDir)

    Note over Cam,NBNS: 阶段 1: 局域网扫描与主机发现 (NetBIOS UDP 137)
    Cam->>NBNS: UDP Broadcast Name Query (* 或 HOSTNAME, port 137)
    NBNS->>Cam: UDP Unicast Name Query Response (IP: 192.168.x.x, B-node)
    Note over Cam: 米家 App 扫描列表中出现设备，用户点击绑定

    Note over Cam,SMB: 阶段 2: SMB 协议协商 (TCP 445)
    Cam->>SMB: TCP Connect :445
    Cam->>SMB: SMB1 Negotiate Request (0xFFSMB, dialects: [NT LM 0.12, SMB 2.???])
    alt 客户端支持 SMB2 升级 (含 SMB 2.??? / 2.002)
        SMB-->>Cam: SMB1 Negotiate Response (选定 SMB2 方言索引)
        Cam->>SMB: SMB2 Negotiate Request (0xFESMB)
        SMB-->>Cam: SMB2 Negotiate Response
        Note over Cam,SMB: 走标准 SMB2.1 管道完成 SessionSetup / TreeConnect / Create / Write
    else 客户端为纯老款 SMB1 (仅 NT LM 0.12)
        SMB-->>Cam: SMB1 NT LM 0.12 Negotiate Response (Guest auth, 64KB buf)
        Cam->>SMB: SMB1 SessionSetupAndX (0x73)
        SMB-->>Cam: SMB1 SessionSetup Response (STATUS_SUCCESS, UID: 1)
        Cam->>SMB: SMB1 TreeConnectAndX (0x75, path: \\HOST\share)
        SMB-->>Cam: SMB1 TreeConnect Response (STATUS_SUCCESS, TID: 1)
        Cam->>SMB: SMB1 NTCreateAndX (0xA2, xiaomi_camera_videos/...)
        SMB->>VFS: 打开/创建文件
        SMB-->>Cam: SMB1 NTCreate Response (FID)
        Cam->>SMB: SMB1 WriteAndX (0x2F, chunk data)
        SMB->>VFS: 写入录像分片
        SMB-->>Cam: SMB1 Write Response (bytes written)
    end
```

---

## 3. 核心设计要点

### 3.1 NetBIOS NBNS 响应器 (`internal/netbios/`)
- 纯标准库实现，监听 `0.0.0.0:137` (UDP)；
- 解码 NetBIOS Name：处理 32 字节半字节（Nibble）编码（RFC 1001/1002）；
- 响应规则：
  - 当查询名称为本机主机名（大写化）、`*`（通配符）、`WORKGROUP` 或配置别名时，封装 Positive Name Query Response；
  - 自动获取局域网主网卡 IPv4 地址，填充至 Answer RR 中；
  - 响应标志：`Flags = 0x8500`（Response, Authoritative, Recursion Desired），TTL 设为 300 秒。

### 3.2 SMB1 / SMB2 双模分发器 (`internal/smb/smb.go`)
- 在读取 4 字节 NetBIOS Session Header 后，判断首字节：
  - `packet[0] == 0xFE`: 走既有 SMB2/3 处理流水线；
  - `packet[0] == 0xFF`: 走 SMB1 处理逻辑。
- SMB1 协议状态机：
  - **`SMB_COM_NEGOTIATE` (0x72)**：
    - 若方言列表包含 `SMB 2.???` 或 `SMB 2.002`，返回方言升级响应（引导客户端转入 SMB2）；
    - 若仅包含 `NT LM 0.12`，返回 NT LM 0.12 协商响应结构（SecurityMode=0x03, Capabilities=0x8000e3fd, SessionKey=0）。
  - **`SMB_COM_SESSION_SETUP_ANDX` (0x73)**：支持 Guest/免密会话，分配 `UID = 1`。
  - **`SMB_COM_TREE_CONNECT_ANDX` (0x75)**：匹配共享名（`share` 或根共享），分配 `TID = 1`。
  - **`SMB_COM_TRANSACTION2` (0x32)**：处理 `QUERY_PATH_INFO` 与 `FIND_FIRST2` 目录探测。
  - **`SMB_COM_NT_CREATE_ANDX` (0xA2)**：创建与打开视频文件目录及分片文件，分配 `FID`。
  - **`SMB_COM_WRITE_ANDX` (0x2F)**：将监控视频二进制数据写入文件。
  - **`SMB_COM_CLOSE` (0x04)**：关闭文件句柄并刷盘。
