# KingBase8 Prometheus Exporter

## 简介

KingBase8 Prometheus Exporter 是一个使用 Go 语言编写的应用程序，用于收集 KingBaseES 数据库（兼容 KingBase8）的性能和状态指标，并以 Prometheus 可识别的格式暴露给 Prometheus Server 进行抓取。

本项目遵循 Prometheus Exporter 的标准设计模式，通过 Go 语言的 `database/sql` 接口和 KingBaseES 官方提供的 `gokb` 驱动连接数据库，执行预定义的 SQL 查询来获取监控数据。

## 特性

*   **Go 语言实现**: 性能高，部署简单，无外部依赖。
*   **Prometheus 标准**: 暴露 `/metrics` 接口，符合 Prometheus 数据模型。
*   **兼容性**: 使用 KingBaseES 官方 Go 驱动，同时兼容 KingBase8 数据库。
*   **核心指标**: 收集数据库连接状态、活跃连接数、缓存命中率、事务统计等核心指标。

## 依赖

*   Go 1.22 或更高版本
*   KingBaseES 数据库实例 (KingBase8)
*   KingBaseES Go 驱动 (`gitea.com/kingbase/gokb`)

## 安装与编译

1.  **克隆项目** (假设您已经将代码保存到 `kingbase-exporter` 目录):
    ```bash
    cd kingbase-exporter
    ```

2.  **初始化 Go 模块并获取依赖**:
    ```bash
    go mod tidy
    ```

3.  **编译 Exporter**:
    ```bash
    go build -o kingbase_exporter
    ```

编译成功后，您将获得一个名为 `kingbase_exporter` 的可执行文件。

## 使用方法

### 运行 Exporter

使用以下命令运行 Exporter。您需要通过 `--kingbase.dsn` 参数提供数据库连接信息。

**注意**: DSN (Data Source Name) 格式为 `host=<host> port=<port> user=<user> password=<password> dbname=<dbname> sslmode=<sslmode>`。

```bash
./kingbase_exporter \
  --web.listen-address=":9300" \
  --kingbase.dsn="host=127.0.0.1 port=54321 user=SYSTEM password=123456 dbname=TEST sslmode=disable"
```

*   `--web.listen-address`: Exporter 监听的地址和端口，默认为 `:9300`。
*   `--kingbase.dsn`: KingBase8 数据库的连接字符串。**请务必替换为您的实际连接信息。**

### Prometheus 配置示例

在您的 `prometheus.yml` 配置文件中添加一个新的 `job`：

```yaml
scrape_configs:
  - job_name: 'kingbase8'
    static_configs:
      - targets: ['<exporter_host>:9300'] # 替换为运行 Exporter 的主机和端口
```

## 暴露的指标 (Metrics)

| 指标名称 | 类型 | 描述 | 来源视图/SQL |
| :--- | :--- | :--- | :--- |
| `kingbase_up` | Gauge | 数据库连接状态 (1: 成功, 0: 失败) | 数据库 Ping |
| `kingbase_active_connections` | Gauge | 数据库活跃连接数 | `SELECT count(*) FROM sys_stat_activity WHERE state = 'active'` |
| `kingbase_cache_hit_ratio_percent` | Gauge | 数据库缓存命中率 (%) | `sys_stat_database` (基于 blks\_hit 和 blks\_read) |
| `kingbase_transactions_committed_total` | Counter | 提交的事务总数 | `sys_stat_database` (基于 xact\_commit) |
| `kingbase_transactions_rolledback_total` | Counter | 回滚的事务总数 | `sys_stat_database` (基于 xact\_rollback) |

**重要提示**:

1.  上述指标的 SQL 查询（特别是 `sys_stat_database` 相关的）是基于 KingBaseES 与 PostgreSQL 兼容的特性设计的。在实际 KingBase8 环境中，请确保相应的系统视图和字段存在。
2.  如果您的 KingBase8 版本不完全兼容 PostgreSQL 的统计视图，您可能需要根据 KingBase8 官方文档提供的视图（如 `sys_stat_*` 系列）来调整 `collectMetrics` 函数中的 SQL 语句。

## 许可证

本项目遵循 MIT 许可证。
