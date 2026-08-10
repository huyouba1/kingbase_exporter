# KingBase8 Prometheus Exporter

## 简介

KingBase8 Prometheus Exporter 是一个使用 Go 语言编写的应用程序，用于收集 **KingbaseES V9（V9R1C10 及以上）** 数据库的性能与状态指标，并以 Prometheus 可识别的格式暴露。

本项目 **严格对齐金仓官方文档（KES V9R1C10 参考手册 / 动态性能视图章节）**：
- 优先使用 KES 原生 `sys_*` 系列统计视图（`sys_stat_database`、`sys_stat_activity`、`sys_stat_user_tables`、`sys_stat_bgwriter`、`sys_stat_archiver`、`sys_stat_replication`、`sys_locks`、`sys_settings`、`sys_tablespace`、`sys_database`）。
- **KES 专有的 OS 级指标视图**：`sys_os_usage`（CPU）、`sys_memory_usage`（内存）、`sys_disk_usage`（磁盘吞吐+延迟）、`sys_tablespace_io_stats`（表空间 IO）、`get_license_validdays()`（授权剩余天数）。
- 对可能不存在的专有视图（低版本 / 未启用插件），采用「**失败降级为 Info 日志并跳过**」的策略，不影响其它通用指标的采集。
- 函数名方面保留 KES 兼容 PG 的通用写法：`pg_database_size()`、`pg_tablespace_size()`（已在官方运维 SQL 汇总中确认可用）。
- **不再使用 PG 旧版已移除的 `waiting` 列**，改用 `wait_event IS NOT NULL` 判定等待中的连接。

## 特性

*   **Go 语言实现**：性能高，部署简单，无外部依赖。
*   **Prometheus 标准**：暴露 `/metrics` 接口，符合 Prometheus 数据模型。
*   **对齐官方文档**：全部视图 / 字段均以 KES V9R1C10 官方文档为准。
*   **覆盖全面**：连接 / 会话、事务 / 缓存命中率（含单库维度）、数据库 & 表空间大小 / IO、扫描方式 / 死锁 / 锁、DML 行数 / 死元组、排序 & 临时文件、WAL/检查点、**归档进程**、**主备复制延迟**、**授权有效期**、**KES 专有 OS 级 CPU/内存/磁盘**。
*   **多维度标签**：`datname`、`state`、`tablespace`、`pid`/`usename`/`application_name`/`client_addr`/`state`/`sync_state`（复制）。
*   **优雅降级**：对可选视图/函数的缺失，输出 Info 级日志后跳过，不中断整体采集。

## 依赖

*   Go 1.22 或更高版本
*   KingbaseES V8 / V9 数据库实例（推荐 V9R1C10）
*   KingbaseES Go 驱动 (`gitea.com/kingbase/gokb`)

## 安装与编译

```bash
cd kingbase-exporter
go mod tidy
go build -o kingbase_exporter
```

## 使用方法

```bash
./kingbase_exporter \
  --web.listen-address=":9300" \
  --kingbase.dsn="host=127.0.0.1 port=54321 user=SYSTEM password=123456 dbname=TEST sslmode=disable"
```

参数说明：
*   `--web.listen-address`: 监听地址，默认 `:9300`。
*   `--web.telemetry-path`: 指标路径，默认 `/metrics`。
*   `--kingbase.dsn`: KES DSN。**生产环境必须使用只读监控账号**（非超级用户），创建与授权方式见下方 [监控账号授权](#监控账号授权只读用户) 章节。该账号需能读取 `sys_stat_*`、`sys_locks`、`sys_settings` 系列视图以及 OS 级视图。

### Prometheus 配置示例

```yaml
scrape_configs:
  - job_name: 'kingbase8'
    static_configs:
      - targets: ['<exporter_host>:9300']
```

---

## 暴露的指标总览

### 1. 存活状态

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_up` | Gauge | 数据库可达性（1=成功，0=失败） |

---

### 2. 连接与会话

| 指标 | 类型 | 标签 | 描述（SQL 来源） |
| :--- | :--- | :--- | :--- |
| `kingbase_active_connections` | Gauge | - | 活跃连接数：`sys_stat_activity WHERE state='active'` |
| `kingbase_connections_total` | Gauge | - | 总连接数：`sys_stat_activity` |
| `kingbase_connections_idle` | Gauge | - | 空闲连接数：`state='idle'` |
| `kingbase_connections_idle_in_transaction` | Gauge | - | 空闲在事务中：`state='idle in transaction'` |
| `kingbase_connections_waiting` | Gauge | - | **等待事件中的连接数**：`wait_event IS NOT NULL AND state <> 'idle'`（不再使用旧版 `waiting` 列） |
| `kingbase_max_connections` | Gauge | - | 配置最大连接数：`sys_settings WHERE name='max_connections'` |
| `kingbase_connection_usage_ratio` | Gauge | - | 连接使用率（0~1）= 当前 / max |
| `kingbase_connections_by_state` | Gauge | `state` | 按会话状态分组 |
| `kingbase_connections_by_database` | Gauge | `datname` | 按数据库分组的连接数 |

---

### 3. 事务 & 缓存命中率（全局 + 按库）

| 指标 | 类型 | 标签 | 描述 |
| :--- | :--- | :--- | :--- |
| `kingbase_cache_hit_ratio_percent` | Gauge | - | 全局缓存命中率 %（`sys_stat_database.blks_hit/(blks_hit+blks_read)`，分母为 0 时默认 100） |
| `kingbase_transactions_committed_total` | Counter | - | 实例累计提交事务数 |
| `kingbase_transactions_rolledback_total` | Counter | - | 实例累计回滚事务数 |

#### 按 `datname` 维度的单库指标（全部带 `datname` 标签，来源 `sys_stat_database`）

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_database_connections` | Gauge | 单库当前后端连接数（`numbackends`） |
| `kingbase_db_xact_commit_total` | Counter | 单库提交事务 |
| `kingbase_db_xact_rollback_total` | Counter | 单库回滚事务 |
| `kingbase_db_blks_read_total` | Counter | 单库磁盘读块 |
| `kingbase_db_blks_hit_total` | Counter | 单库共享缓冲命中块 |
| `kingbase_db_cache_hit_ratio_percent` | Gauge | 单库缓存命中率 % |
| `kingbase_db_tup_returned_total` | Counter | 查询返回的元组数 |
| `kingbase_db_tup_fetched_total` | Counter | 从基表抓取的元组数 |
| `kingbase_db_tup_inserted_total` | Counter | 插入行数 |
| `kingbase_db_tup_updated_total` | Counter | 更新行数 |
| `kingbase_db_tup_deleted_total` | Counter | 删除行数 |
| `kingbase_db_conflicts_total` | Counter | 恢复冲突取消次数 |
| `kingbase_db_deadlocks_total` | Counter | 死锁次数 |
| `kingbase_db_temp_files_total` | Counter | 临时文件个数 |
| `kingbase_db_temp_bytes_total` | Counter | 临时文件字节数 |
| `kingbase_db_sorts_total` | Counter | 排序次数 |
| `kingbase_db_sort_rows_total` | Counter | 排序行数 |

---

### 4. 数据库 / 表空间大小（`pg_database_size` / `pg_tablespace_size`）+ 表空间 IO

| 指标 | 类型 | 标签 | 描述 |
| :--- | :--- | :--- | :--- |
| `kingbase_cluster_size_bytes` | Gauge | - | 实例总大小 = `sum(pg_database_size(datname))` |
| `kingbase_database_size_bytes` | Gauge | `datname` | 单库大小（字节） |
| `kingbase_tablespace_size_bytes` | Gauge | `tablespace` | 表空间大小（字节） |

#### KES 专有的 `sys_tablespace_io_stats`（若视图不存在则跳过）

| 指标 | 类型 | 标签 | 描述 |
| :--- | :--- | :--- | :--- |
| `kingbase_tablespace_reads_total` | Counter | `tablespace` | 表空间累计读次数 |
| `kingbase_tablespace_writes_total` | Counter | `tablespace` | 表空间累计写次数 |
| `kingbase_tablespace_read_bytes_total` | Counter | `tablespace` | 表空间累计读字节数 |
| `kingbase_tablespace_write_bytes_total` | Counter | `tablespace` | 表空间累计写字节数 |

---

### 5. 查询性能：扫描方式 / 死锁 / 锁

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_seq_scans_total` | Counter | 用户表累计顺序扫描次数（`sys_stat_user_tables.seq_scan`） |
| `kingbase_idx_scans_total` | Counter | 用户表累计索引扫描次数（`sys_stat_user_tables.idx_scan`） |
| `kingbase_seq_scan_ratio` | Gauge | 顺序扫描占比 = seq/(seq+idx)，0~1，越小越好 |
| `kingbase_index_usage_ratio_percent` | Gauge | 索引扫描占比 %，越大越好 |
| `kingbase_deadlocks_total` | Counter | 全局累计死锁数（`sum(sys_stat_database.deadlocks)`） |
| `kingbase_locks_waiting_sessions` | Gauge | 等待锁的会话数（`sys_locks WHERE NOT granted`，DISTINCT pid） |
| `kingbase_locks_granted_total` | Gauge | 当前已持有的锁数量（`sys_locks WHERE granted`） |

---

### 6. 行级 DML & 膨胀监控（`sys_stat_user_tables`）

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_rows_inserted_total` | Counter | 累计 INSERT 行数（`n_tup_ins`） |
| `kingbase_rows_updated_total` | Counter | 累计 UPDATE 行数（`n_tup_upd`） |
| `kingbase_rows_deleted_total` | Counter | 累计 DELETE 行数（`n_tup_del`） |
| `kingbase_live_tuples` | Gauge | 估算活跃元组数（`n_live_tup`） |
| `kingbase_dead_tuples` | Gauge | 估算死元组数（`n_dead_tup`）→ 判定是否需要 VACUUM |

---

### 7. 排序 & 临时文件（跨库汇总自 `sys_stat_database.sorts/sort_rows/temp_*`）

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_sorts_total` | Counter | 排序操作次数 |
| `kingbase_sort_rows_total` | Counter | 排序总行数 |
| `kingbase_temp_files_total` | Counter | 临时文件创建总数（work_mem 不够时产生磁盘排序/Hash） |
| `kingbase_temp_bytes_total` | Counter | 临时文件写入总字节数 |

---

### 8. WAL / BgWriter / 检查点（`sys_stat_bgwriter`）

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_checkpoints_timed_total` | Counter | 定时触发检查点 |
| `kingbase_checkpoints_req_total` | Counter | 请求触发检查点（WAL 填满等） |
| `kingbase_checkpoint_write_time_ms_total` | Counter | 检查点写缓冲耗时（ms） |
| `kingbase_checkpoint_sync_time_ms_total` | Counter | 检查点 fsync 同步耗时（ms） |
| `kingbase_buffers_checkpoint_total` | Counter | 检查点刷出缓冲区页 |
| `kingbase_buffers_clean_total` | Counter | 后台写进程刷出缓冲区页 |
| `kingbase_maxwritten_clean_total` | Counter | Bgwriter 因达到最大写入而停止的次数 |
| `kingbase_buffers_backend_total` | Counter | 后端进程（会话）直接刷出缓冲区页 |
| `kingbase_buffers_alloc_total` | Counter | 新分配的缓冲区页 |

---

### 9. 归档进程（`sys_stat_archiver`，若视图不可用则跳过）

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_archiver_archived_total` | Counter | 成功归档的 WAL 文件数 |
| `kingbase_archiver_failed_total` | Counter | 归档失败次数（持续增加应立刻告警） |

---

### 10. 主备复制（`sys_stat_replication`，若视图不可用则跳过）

标签：`pid`, `usename`, `application_name`, `client_addr`, `state`, `sync_state`

| 指标 | 类型 | 描述（LSN 字节差） |
| :--- | :--- | :--- |
| `kingbase_replication_lag_replay_bytes` | Gauge | 主端发送 LSN - 备端重放 LSN（真实应用延迟） |
| `kingbase_replication_lag_write_bytes` | Gauge | 主端发送 LSN - 备端写到内核缓存 LSN |
| `kingbase_replication_lag_flush_bytes` | Gauge | 主端发送 LSN - 备端 fsync 刷盘 LSN |

> 告警建议：`replay_lag_replay_bytes` 持续 > 1GB 或随时间增长不收敛。

---

### 11. 授权有效期（KES 专有 `get_license_validdays()`，若函数不可用则跳过）

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_license_valid_days` | Gauge | 授权剩余天数（负值=已过期） |

---

### 12. KES 专有 OS 级指标（`sys_os_usage` / `sys_memory_usage` / `sys_disk_usage`，若视图不可用则跳过）

#### CPU

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_os_cpu_usage_percent` | Gauge | 系统总 CPU 使用率 % |
| `kingbase_os_cpu_user_percent` | Gauge | 用户态 CPU % |
| `kingbase_os_cpu_system_percent` | Gauge | 内核态 CPU % |

#### 内存

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_os_memory_total_bytes` | Gauge | 系统总内存（字节） |
| `kingbase_os_memory_used_bytes` | Gauge | 已用内存（字节） |
| `kingbase_os_memory_free_bytes` | Gauge | 空闲内存（字节） |
| `kingbase_os_memory_usage_percent` | Gauge | 内存使用率 %（自动计算） |

#### 磁盘 I/O 全局汇总

| 指标 | 类型 | 描述 |
| :--- | :--- | :--- |
| `kingbase_os_disk_read_bytes_per_second` | Gauge | 当前磁盘读吞吐（B/s） |
| `kingbase_os_disk_write_bytes_per_second` | Gauge | 当前磁盘写吞吐（B/s） |
| `kingbase_os_disk_read_latency_ms` | Gauge | 当前磁盘读延迟（ms）→ >50ms 建议告警 |
| `kingbase_os_disk_write_latency_ms` | Gauge | 当前磁盘写延迟（ms）→ >50ms 建议告警 |

---

## 建议的关键告警阈值

| 指标 | 阈值 | 说明 |
| :--- | :--- | :--- |
| `kingbase_up` | `== 0` | 数据库不可达，P1 |
| `kingbase_connection_usage_ratio` | `> 0.85` | 连接使用率超 85% |
| `kingbase_cache_hit_ratio_percent` | `< 95` | OLTP 场景全局缓存命中率偏低 |
| `kingbase_seq_scan_ratio` | `> 0.3` | 全表扫描过多 → 考虑索引 |
| `kingbase_dead_tuples / kingbase_live_tuples` | `> 0.2` | 死元组>20% → 需 VACUUM |
| `kingbase_locks_waiting_sessions` | `> 0` 持续 5min | 锁等待堆积 |
| `kingbase_archiver_failed_total`（增量） | 持续增加 | 归档失败，P1 |
| `kingbase_replication_lag_replay_bytes` | `> 1024*1024*1024` | 复制回放延迟超 1GB |
| `kingbase_license_valid_days` | `< 30` | 授权剩余不足 30 天 |
| `kingbase_os_cpu_usage_percent` | `> 85` 持续 5min | CPU 压力 |
| `kingbase_os_memory_usage_percent` | `> 90` | 内存压力（可能触发 swap） |
| `kingbase_os_disk_read/write_latency_ms` | `> 50` | 磁盘 I/O 延迟恶化 |

---

## 说明与版本兼容

1.  **视图命名规则**：KES 的统计视图全部使用 `sys_` 前缀（PG 兼容的 `pg_*` 视图在 KES 中通常也作为同义词存在，但本 exporter 统一使用官方文档推荐的 `sys_` 前缀）。
2.  **大小函数保留 `pg_` 前缀**：`pg_database_size()` / `pg_tablespace_size()` 是 KES 官方运维 SQL 与官方示例中明确使用的兼容函数名，生产可用。
3.  **可选视图降级策略**：以下指标为 KES V9 新版或需启用插件时才存在的视图，**采集失败会以 Info 日志输出并跳过，不影响其它通用指标**：
    -   `sys_tablespace_io_stats`（表空间 IO 统计）
    -   `sys_stat_archiver`（归档进程）
    -   `sys_stat_replication`（主备复制 → 主节点上执行可见）
    -   `get_license_validdays()`（授权有效期）
    -   `sys_os_usage` / `sys_memory_usage` / `sys_disk_usage`（KES 专有 OS 指标视图，可能需要超级用户权限或启用对应组件）
4.  **移除的旧字段**：KES V9 不再使用 `sys_stat_activity.waiting` 列（PG 也在新版本中删除），因此 `kingbase_connections_waiting` 改为基于 `wait_event IS NOT NULL AND state <> 'idle'` 判定。
5.  **账号权限建议**：详见下方 [监控账号授权](#监控账号授权只读用户) 章节。

---

## 监控账号授权（只读用户）

> **依据**：金仓官方文档《安全管理指南》3.1.5.1 预定义角色 / 3.3.4.3 管理视图权限，以及金仓官方技术文档明确说明 —— **KingbaseES V9 的 `sys_` 前缀统计视图默认对普通用户不可见，必须由超级用户显式 `GRANT SELECT`**。

生产环境严禁使用 `SYSTEM` / 超级用户作为 exporter 连接账号。请用超级用户登录后执行下方脚本，创建一个**只读监控账号** `kb_monitor`。

### 方式 A：使用预定义角色（推荐，KES V9 支持）

若你的 KES 版本支持 PG 兼容的预定义角色（`pg_monitor` / `pg_read_all_stats`），可一步到位授权所有统计视图：

```sql
-- 以 SYSTEM 或 sysdba 超级用户登录执行
CREATE USER kb_monitor WITH PASSWORD '请替换为强密码';

-- 授予监控预定义角色（自动包含 sys_stat_* / sys_locks / sys_settings 的 SELECT 权限）
GRANT pg_monitor TO kb_monitor;

-- 允许连接目标数据库（替换 TEST 为实际库名）
GRANT CONNECT ON DATABASE TEST TO kb_monitor;

-- 双重只读保护：会话级强制只读事务，防止误写
ALTER USER kb_monitor SET default_transaction_read_only = on;
```

> 若 `GRANT pg_monitor TO kb_monitor;` 报错「role does not exist」，说明当前 KES 版本未启用 PG 兼容预定义角色，请改用下方方式 B。

### 方式 B：逐视图显式授权（兼容所有 KES 版本）

适用于未启用预定义角色、或需要精确最小权限的场景。覆盖本 exporter 用到的 **14 个视图 + 3 个函数**：

```sql
-- ============ 1. 创建只读监控用户 ============
-- 以 SYSTEM 超级用户登录执行
CREATE USER kb_monitor WITH PASSWORD '请替换为强密码';

-- 会话强制只读（双重保险，即便拿到权限也无法 DML/DDL）
ALTER USER kb_monitor SET default_transaction_read_only = on;

-- ============ 2. 授予目标库连接权限 ============
-- 替换 TEST 为 exporter 实际监控的库名；多库则重复执行
GRANT CONNECT ON DATABASE TEST TO kb_monitor;

-- 切换到目标库（ksql 用 \c，图形工具需重新连接该库）
\c TEST

-- 允许访问 sys_catalog 模式（所有 sys_ 系统视图所在 schema）
GRANT USAGE ON SCHEMA sys_catalog TO kb_monitor;

-- ============ 3. 基础统计视图（必须，对应 exporter 核心指标） ============
GRANT SELECT ON sys_stat_activity    TO kb_monitor;  -- 会话/连接
GRANT SELECT ON sys_stat_database    TO kb_monitor;  -- 事务/缓存/死锁
GRANT SELECT ON sys_stat_user_tables TO kb_monitor;  -- DML/扫描/死元组
GRANT SELECT ON sys_stat_bgwriter    TO kb_monitor;  -- WAL/检查点/BgWriter
GRANT SELECT ON sys_database         TO kb_monitor;  -- 数据库列表
GRANT SELECT ON sys_tablespace       TO kb_monitor;  -- 表空间列表
GRANT SELECT ON sys_locks            TO kb_monitor;  -- 锁等待
GRANT SELECT ON sys_settings         TO kb_monitor;  -- 配置项（max_connections 等）

-- ============ 4. 可选视图（视图不存在时 exporter 自动跳过，不影响采集） ============
-- 归档进程（主节点）
GRANT SELECT ON sys_stat_archiver      TO kb_monitor;
-- 主备复制延迟（主节点）
GRANT SELECT ON sys_stat_replication   TO kb_monitor;
-- 表空间 IO 统计（KES V9 专有，部分版本/插件才存在）
GRANT SELECT ON sys_tablespace_io_stats TO kb_monitor;

-- ============ 5. KES 专有 OS 级视图（可选，可能需要超级用户或启用组件） ============
GRANT SELECT ON sys_os_usage     TO kb_monitor;  -- CPU 使用率
GRANT SELECT ON sys_memory_usage TO kb_monitor;  -- 内存使用率
GRANT SELECT ON sys_disk_usage   TO kb_monitor;  -- 磁盘吞吐/延迟

-- ============ 6. 函数执行权限 ============
-- 大小函数（KES 官方运维推荐的 PG 兼容函数名）
GRANT EXECUTE ON FUNCTION pg_database_size(name)      TO kb_monitor;
GRANT EXECUTE ON FUNCTION pg_tablespace_size(name)    TO kb_monitor;
-- 授权剩余天数（KES 专有，函数不存在时 exporter 自动跳过）
GRANT EXECUTE ON FUNCTION get_license_validdays()     TO kb_monitor;
```

> **说明**：
> - 步骤 4 / 5 / 6 中若某个视图或函数在你的 KES 版本中不存在，对应 `GRANT` 语句会报 `does not exist` 错误，**直接忽略该条即可**，exporter 运行时会自动降级跳过。
> - `GRANT SELECT ON ALL TABLES IN SCHEMA sys_catalog TO kb_monitor;` 也是一种批量写法，但会授予所有系统视图的查询权，权限范围偏大，**不推荐**用于生产最小权限场景。

### 验证授权

用 `kb_monitor` 登录目标库，执行以下验证（应全部返回数据，无权限报错）：

```sql
-- 以 kb_monitor 登录
\c TEST kb_monitor

-- 验证核心视图可读
SELECT count(*) FROM sys_stat_activity;
SELECT count(*) FROM sys_stat_database;
SELECT count(*) FROM sys_locks;
SELECT name, setting FROM sys_settings WHERE name = 'max_connections';

-- 验证大小函数可执行
SELECT pg_database_size(current_database());

-- 验证只读保护生效（应报错：cannot execute INSERT in a read-only transaction）
INSERT INTO pg_database(datname) VALUES ('test_readonly');
```

### pg_hba.conf 网络层加固（可选，生产建议）

在数据库服务器的 `data/pg_hba.conf` 中限制 `kb_monitor` 仅允许监控服务器 IP 连接，避免账号泄露后被任意主机利用：

```ini
# 仅允许 192.168.1.100 的监控服务器以 kb_monitor 身份连接
host    all    kb_monitor    192.168.1.100/32    scram-sha-256
```

修改后重载配置生效（无需重启实例）：

```sql
SELECT sys_reload_conf();
```

### DSN 配置示例

授权完成后，exporter 启动参数使用只读账号：

```bash
./kingbase_exporter \
  --web.listen-address=":9300" \
  --kingbase.dsn="host=192.168.1.100 port=54321 user=kb_monitor password=强密码 dbname=TEST sslmode=disable"
```

## 许可证

MIT。
