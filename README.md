# DiskMon

DiskMon 是一个基于 `smartctl` 的轻量级磁盘 SMART 健康监控与告警服务，内置单文件嵌入式 Web 控制台、SQLite 历史存储与 Prometheus 指标导出。

## 核心能力

- **全协议与 RAID 多盘采集**：
  - 兼容 SATA/ATA、NVMe、SAS/SCSI、USB 硬盘盒及硬件 RAID 控制器（MegaRAID / CCISS / 3ware / Areca / AACRAID / HighPoint）多盘监控（自动使用 `(path, type)` 复合键隔离）
  - 支持 `/dev/disk/by-id` 持久化路径、自定义磁盘别名/槽位标签与 `-n standby|idle|sleep` 休眠保护
  - 精确识别 `smartctl` 退出码位掩码，打开设备失败不污染历史快照
- **一键扫描与 SMART 自检**：
  - Settings 页面一键扫描本机磁盘（`smartctl --scan-open -j`），优先推荐 `/dev/disk/by-id`
  - 详情弹窗一键触发 `Short` / `Long` SMART 自检并查看自检日志
- **多维度健康告警与告警历史**：
  - 支持 SMART 失败/恢复、HDD 与 NVMe 分级温度阈值、坏道/媒体错误/缺陷列表增长、NVMe 寿命磨损与备用空间预警、连续采集失败告警
  - 告警事件持久化至 SQLite `alert_events` 表，Dashboard 直接展示近期告警历史
- **7 种通知渠道与定期健康报告**：
  - 内置 **Webhook**、**企业微信应用（WeCom App，共享 Token 缓存与过期自动刷新）**、**Telegram**、**Email (SMTP)**、**钉钉（加签）**、**飞书（加签）**、**Bark**
  - 所有渠道密钥与监控 Token 均支持脱敏隐藏与留空保留
  - 支持 Interval / 5 段 Cron 定期巡检报告，展示服务器时区、下次运行时间与同步投递结果
- **现代前端与可观测性**：
  - 顶部 KPI 概览、行内温度 Sparkline 微折线图、筛选搜索、深/浅色主题、AJAX 无刷新更新
  - 详情弹窗支持字段检索、异构数组列并集、异常 ATA/NVMe 指标高亮、原始 JSON 复制/下载、Retina 自适应悬停趋势图与 CSV 导出
  - 内置 Prometheus `/metrics`（支持会话/Bearer Token/公开开关）、日志级别热更新、在线脱敏日志尾部查看、可信反代网段限流及严格 CSP 安全响应头

## 模块架构

```text
.
├── main.go
├── config.yaml.example
├── Dockerfile
├── docker-compose.yml
└── internal
    ├── config      # 线程安全配置读写、深拷贝、原子落盘与快照回滚
    ├── db          # SQLite WAL 存储、复合索引、批量近况查询、告警历史与自动裁剪
    ├── logx        # 并发安全滚动日志、热更新日志级别与尾部读取
    ├── smart       # 多协议解析器、有界并发采集器、多维告警引擎、磁盘扫描与自检触发
    ├── notify      # 7 种通知渠道、工厂、同步/异步派发器、WeCom Token 缓存与日志脱敏
    ├── report      # Interval / Cron 定期健康报告调度器
    ├── service     # 应用服务层（配置校验/回滚、鉴权、SMART 查询/趋势/CSV、Prometheus 导出）
    └── web         # HTTP 传输层（CSP/Panic 恢复、反代 IP 限流、页面/API 路由、嵌入式前端）
```

## 快速开始

```bash
cp config.yaml.example config.yaml
htpasswd -bnBC 10 '' 'your-strong-password' | tr -d ':\n'
```

将生成的 bcrypt 哈希填入 `config.yaml` 的 `auth.password_hash`，然后本地或容器启动：

```bash
go run . ./config.yaml
# 或
docker compose up -d --build
```

## 主要 API 接口

| 路径 | 方法 | 说明 |
| :--- | :--- | :--- |
| `/healthz` | `GET` | 健康检查 |
| `/metrics` | `GET` | Prometheus 指标导出（支持 Bearer Token 或会话鉴权） |
| `/login` / `/logout` | `GET`/`POST` | 登录鉴权与注销（`POST /logout`） |
| `/api/disks` | `GET` | 舰队 KPI 摘要、全盘状态与近 12 点温度 Sparkline |
| `/api/disks/scan` | `GET` | 扫描本机磁盘并解析 `/dev/disk/by-id` |
| `/api/collect` | `POST` | 立即触发一轮全盘采集 |
| `/api/smart/{disk}` | `GET` | 获取指定磁盘最新原始 SMART JSON（同时支持 `?disk=`） |
| `/api/smart/history` | `GET` | 历史快照列表 |
| `/api/smart/record` | `GET` | 单条快照原始 JSON |
| `/api/smart/trend` | `GET` | 指定 JSON 路径时序趋势 |
| `/api/smart/trend.csv` | `GET` | 趋势数据 CSV 导出 |
| `/api/smart/selftest` | `POST` | 触发 `short` / `long` SMART 自检 |
| `/api/alerts` | `GET` | 查询历史告警事件 |
| `/api/logs` | `GET` | 查看脱敏后的最近日志尾部 |
| `/api/settings` | `POST` | 更新并原子落盘全部设置（支持日志级别热更新） |
| `/api/notify/test` | `POST` | 测试指定通知渠道 |
| `/api/report/send-now` / `/api/report/status` | `POST`/`GET` | 手动触发报告与查看调度状态/时区 |

## 验证

```bash
go vet ./...
go test -race -count=1 ./...
```
