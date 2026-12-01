# 用户体验导航性能基线

## 测量口径

使用真实生产前端、Go HTTP 服务及隔离数据库，不使用 API mock。所有测量采用浏览器单调时钟。

- 冷文档：每次新建浏览器上下文，直接进入目标路由，从 navigationStart 计时。浏览器进程及操作系统缓存不重启。
- 热导航：在已有会话中使用真实侧栏点击，从捕获阶段 click 事件开始计时；先预热所有目标路由模块，不预先缓存业务响应。
- 页面框架：检测目标页面的可见标题或工具栏；有效内容：检测明确的业务数据标记，而非骨架屏、加载提示或错误状态。再等待一次 animation frame，得到浏览器呈现机会的近似值。此指标不是实际显示器像素呈现时间。
- 运营首页要求真实数字统计，设备与公告页面要求存在指定合成记录。测试只在隔离环境运行。
- 输出每次原始耗时、资源路径（不含查询字符串）、传输字节数及资源耗时；按 nearest-rank 计算 P50、P95、最大值。小样本 P95 仅为描述性统计，不作验收门槛。

## 初始实测：2026-11-28

源码 `a1922d6`，Windows / AMD Ryzen AI 9 H 365，Chromium 158.0.8127.37 headless，1440×900，实际 Go 服务与独立 MySQL 8.0.46（非目标 8.4），持久化参数 innodb_flush_log_at_trx_commit=1、sync_binlog=1。数据库未初始化，测试对象为初次配置页面。

| 指标 | 样本数 | P50 (ms) | P95 (ms) | 最大值 (ms) |
| --- | ---: | ---: | ---: | ---: |
| 初始化页标题 | 10 | 114.4 | 249.8 | 249.8 |
| 初始化页表单控件 | 10 | 116.2 | 255.3 | 255.3 |

原始表单控件时间（ms）：255.3, 131.3, 114.7, 116.2, 125.3, 128.1, 122.4, 112.8, 108.6, 110.5。

第一轮资源记录中，17 个已完成资源的 transferSize 合计 1,045,870 字节；两套字体分别占 429,400 和 304,784 字节，约占 70.2%。这是单次传输观察，不能据此断定字体是关键路径瓶颈；后续使用保持字体外观一致的 A/B 验证。

此次未完成业务数据初始化，因此运营首页、设备、公告页面的冷/热导航、WebView2 原生启动与帧率、SOS、接口分位数均尚未实测。不得将初始化页数据视为这些指标达标。临时数据库与服务在本次测量结束后关闭并清理。

## 复现

构建生产前端，将 dist 内嵌到 Go 服务，使用独立测试数据库并启动回环地址服务。安装 `frontend/qa` 锁定依赖与 Chromium（或指定本机浏览器）。在 PowerShell 7 中：

```powershell
Set-Location frontend/qa
$env:CARE_NAV_TEST_ONLY = '1'
$env:CARE_NAV_BASE = 'http://127.0.0.1:18761'
$env:CARE_NAV_SOURCE = git rev-parse HEAD
$env:CARE_NAV_DB_VERSION = '8.4.x'
$env:CARE_NAV_COLD_RUNS = '10'
node navigation-baseline.cjs --setup-only
```

初始化页模式只适用于未配置管理员的独立实例。业务模式须在独立实例按项目正常初始化流程创建管理员，并经正常业务接口创建标题为 Navigation QA notice 的公告和别名为 Navigation QA device 的设备。由运行环境提供专用测试账号的 CARE_NAV_PHONE / CARE_NAV_PASSWORD，不将密码写入报告、仓库或命令历史。

```powershell
$env:CARE_NAV_WARM_RUNS = '30'
node navigation-baseline.cjs
```

结果位于 QA 的 artifacts 目录。业务模式代码已通过语法检查，但此次未完成真实业务路径执行；复现后才能作为业务性能基线。浏览器测试不代替原生 WebView2 验收。
