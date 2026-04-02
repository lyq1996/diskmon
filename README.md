# diskmon

diskmon 是一个基于 `smartctl` 的磁盘 SMART 监控服务，提供：
- 周期采集磁盘健康数据并持久化
- Web 仪表盘查看最新状态与历史详情
- 趋势分析（按 JSON 路径提取时序）
- 失败/恢复 webhook 告警
- 基于会话的登录鉴权与设置管理

---

## 1. 项目介绍

### 1.1 核心能力
- **定时采集**：按配置间隔自动执行 `smartctl -a -j`
- **状态展示**：Dashboard 展示温度、健康状态、最近更新时间
- **历史追踪**：支持按磁盘查看历史快照与单条原始记录
- **趋势分析**：对任意 JSON 路径生成趋势点
- **告警通知**：SMART 失败触发 `FAILED`，恢复触发 `RECOVERED`
- **配置热更新**：设置页可更新采集间隔、保留条数、监控磁盘、通知地址等

### 1.2 适用场景
- 家庭/小型服务器磁盘健康巡检
- NAS 主机硬盘状态长期观察
- 轻量化运维监控补充（无需引入大型监控栈）

---

## 2. 当前架构

### 2.1 分层结构
- **web 层（`internal/web`）**
  - 路由、鉴权、模板渲染、API 入参与响应封装
- **service 层（`internal/service`）**
  - 业务编排与参数校验（设置更新、SMART 读取/趋势提取）
- **smart 层（`internal/smart`）**
  - 调用 `smartctl` 执行采集、并发/超时控制、告警触发
- **db 层（`internal/db`）**
  - SQLite 读写与历史数据裁剪
- **config 层（`internal/config`）**
  - 配置加载、线程安全读写与落盘
- **notify 层（`internal/notify`）**
  - webhook 通知发送与抽象

### 2.2 运行数据流（简化）
1. `main.go` 加载配置与数据库，初始化 collector 和 HTTP server  
2. collector 定时采集 SMART JSON 写入 SQLite  
3. web API 通过 service 层读取/处理数据并返回统一 envelope  
4. 前端 dashboard/settings 页面调用 API 展示与管理  
5. SMART 失败/恢复时由 notify 发送 webhook  

### 2.3 API 返回契约
成功：
```json
{
  "data": {}
}
```

失败：
```json
{
  "error": {
    "code": "INVALID_ARGUMENT",
    "message": "human readable message",
    "request_id": "optional request id"
  }
}
```

---

## 3. 模块结构

```text
.
├── main.go
├── config.yaml
└── internal
    ├── config      # 配置模型、加载/保存、鉴权配置校验
    ├── db          # SQLite schema、SMART 记录读写、裁剪
    ├── notify      # 告警接口与 webhook 实现（FAILED/RECOVERED）
    ├── service     # 应用服务层（设置、SMART history/record/trend）
    ├── smart       # smartctl 采集调度、并发控制、超时、告警触发
    └── web         # HTTP 路由、鉴权、模板、API handlers
```

---

## 4. 使用说明

### 4.1 依赖要求
- Go `1.25.0`
- 系统可执行 `smartctl`（通常来自 smartmontools）

### 4.2 准备配置
默认读取项目根目录 `config.yaml`，也可通过命令行参数指定路径。

示例：
```yaml
port: 8080
interval: 3600
db_path: diskmon.db
retention_count: 500

auth:
  username: admin
  password_hash: "$2y$10$xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"

notify:
  webhook_url: "https://example.com/disk-alert"

disks:
  - path: /dev/sda
    type: sat
  - path: /dev/nvme0
    type: nvme
```

`auth.password_hash` 可用如下命令生成（bcrypt）：
```bash
htpasswd -bnBC 10 '' <password> | tr -d ':\n'
```

### 4.3 启动服务
默认配置文件：
```bash
go run .
```

指定配置文件：
```bash
go run . /path/to/config.yaml
```

启动后访问：
- `http://127.0.0.1:8080/login`

### 4.4 常用页面与接口
- 页面
  - `GET /login`
  - `GET /`
  - `GET /settings`
- 健康检查
  - `GET /healthz`
- API（需登录）
  - `POST /api/settings`
  - `POST /api/collect`
  - `GET /api/smart/{disk}`
  - `GET /api/smart/history?disk=...&limit=...`
  - `GET /api/smart/record?id=...`
  - `GET /api/smart/trend?disk=...&path=...&limit=...`

### 4.5 验证与测试
```bash
go test ./...
```

---

## 5. 当前实现要点（Phase 1 / Phase 2）

- 引入 `service` 应用层，减少 web 层业务泄漏
- `/api/settings` 强化请求策略（Content-Type、大小限制、unknown field 拒绝）
- SMART 相关 API 统一 envelope 返回
- collector 具备并发上限与单盘超时治理
- 趋势接口支持更稳健的数值提取（含数字字符串）
- 通知支持失败与恢复双事件，失败事件按磁盘抑制频繁重复发送
