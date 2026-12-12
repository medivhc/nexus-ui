# nexus-ui 协调者总览
阶段0：W-01 设计（信息架构/数据获取层/渲染方案）→W-02 骨架。
阶段1：W-10 nexus 数据适配层（CLI JSON→统一模型）；W-11 设备/服务拓扑视图；W-12 流量与巡检状态面板；W-13 移动端适配（Android WebView/PWA）；W-14 发布（nexus publish + 锚点静态双通道）；W-15 e2e。
D1：Go 后端+纯前端（无构建链依赖，vanilla/htmx 优先）；D2：只读 MVP 起步（不做改配置操作）；D3：手机 .internal 直访优先。
