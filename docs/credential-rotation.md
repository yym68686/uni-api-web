# 托管渠道的凭据轮换

在「来源设置」中选择渠道，点击「轮换密钥」。来源管理员可以查看当前密钥和候选密钥的非敏感版本 ID、网关进程、消费进程、旧请求数和历史任务。平台用户、BYOK 和供应商密钥保持原样。

## 部署与绑定

先升级控制台和统计服务，随后升级网关和消费端。业务切换前，确认所有仍能接收请求的进程都运行兼容版本，包含旧流量路径和后台工作进程。核对实际在服集合和回执。配置的副本数是校验项之一，心跳超时无法证明进程已停止。轮换期间暂停并发部署。成员意外变化后，先通过运行平台确认原进程已退出，再核对新实例并重新验证。

使用部署系统的密钥配置。所有身份独立随机生成，至少 32 字节。以下环境变量仅用于服务端。

| 配置 | 作用 |
| --- | --- |
| ROTATION_SOURCE_ID、ROTATION_GATEWAY_BASE | 来源 ID 与绑定的网关根地址，地址不含 /v1 |
| ROTATION_GATEWAY_REPLICAS、ROTATION_CONSUMER_REPLICAS | 预期的网关进程数与每个绑定的消费进程数 |
| ROTATION_BINDINGS | JSON 数组。每条记录提供 channel_id、caller_id、workload、label，可选 split_control 和 rotation_days |
| ROTATION_OPERATOR_TOKEN | 仅控制台部署持有。仅授权对应来源的运维操作 |
| ROTATION_LINK_KEY | 控制台持有主密钥。各消费服务分别持有派生密钥 |
| UNI_API_MANAGEMENT_TOKEN | 控制台网关观察身份。可以在 Responses、Chat、Messages、SystemOne 和 Gemini 原生接口上携带目标渠道执行定向检测，网关继续校验渠道与协议 |
| UNI_API_CONFIG_ACCESS_TOKEN | 控制台到网关的配置管理身份 |
| FACTS_INGEST_TOKEN、UNI_API_RUNTIME_CONFIG_TOKEN、UNI_API_CONTROL_RESTORE_TOKEN | 网关到控制台的统计、托管同步和恢复身份 |
| ROTATION_STRICT_ROLES | 确认各独立身份已工作后设为 true，关闭历史兼容认证 |
| ROTATION_QUIET_WINDOW | 默认 2m。最少 30s，配合全部实例与旧请求排空回执使用 |

workload 对应独立部署，同一部署可绑定多条渠道。多条绑定必须提供 workload。派生值是以主密钥原始文本为密钥对三个 UTF-8 字段 workload（固定字面值）、来源 ID、工作负载名逐一追加零字节后的整体做 HMAC-SHA256 得到的小写十六进制文本。双方的轮询与响应签名绑定来源、请求随机数、时间和完整报文。凭据只由消费服务生成，控制台仅接收验证摘要。授权目的地在部署时固定。只使用有访问隔离的服务网络或经过认证的 HTTPS。

初次拆分时，把使用同一旧凭据的所有消费渠道都列入绑定，逐项核实组织、地址和调用方。对共用旧版的渠道设置 split_control 为 true。首次轮换会同时登记全部消费端，全部通过预检后才发出切换指令。此模式不保存可回退的旧密钥。后续每个渠道有自己的业务版本，原有计费账户只保留一份。未确认所有消费方时不要启动。

首次部署保持兼容认证。通过已授权的状态接口取得 management_caller_id 和 config_admin_id，分别绑定网关的 UNI_API_MANAGEMENT_CALLER_ID 和 UNI_API_MANAGED_ADMIN_ID。更新网关后，使用 verify_roles 检查两种对外管理调用，核对事实入库、恢复绑定及配置回执。待旧进程离开后开启严格模式。请长期保留各服务的新身份和每个消费者的加密密钥。撤销后不能恢复只支持旧认证的程序或回滚撤销记录。

## 操作与故障恢复

来源管理员使用 GET 和 POST /v1/sources/{id}/credential-rotations。运维通道使用同一语义的 /v1/credential-operator/{id} 和专用 X-Rotation-Operator 请求头。GET 返回绑定、任务、在线成员及策略代次。POST 提供 action、operation_id、channel_id、expected_revision。使用 start 开始任务，响应丢失时重试原操作 ID。审计表 console_credential_events 记录来源、任务、阶段、操作者和时间。

- cancel 仅在切换指令发出前有效。共用旧密钥的任务一起取消。
- revalidate 需要先核实来源版本和在服进程。目录不一致时先解决目录差异。
- rollback 仅适用于仍可信且尚未撤销的旧版本。消费端会重新预热和提交，代次递增。
- emergency_revoke 跳过常规观察窗，要求切换回执和新版已生效，会立即拒绝旧版新请求。不可用于回退。
- 观察窗内若新版出现认证、限流异常，或只有失败样本，将暂停自动撤销。没有真实推理的渠道须区分目录确认与实际业务。
- rotation_days 默认关闭。可设 1 到 3650。首次成功切换后，消费端轮询可按上次完成时间发起后续轮换。到期前七天显示提醒，取消或回退会暂停自动轮换。

控制台失联时，在役进程继续使用已安装的配置。待连接恢复再核对状态，避免重复派发付费请求。完整恢复需要保留独立的凭据策略表、撤销记录和任务日志。
