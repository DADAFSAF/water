# CASE-WATER-0005 同步演化丢失来源错误码和页面重复恢复无效提交

对照同步和异步入口时，发现同步 HTTP 将三个来源错误统一写为 service_unavailable。异步回执仍保留原任务错误码，造成同一输入两条交付路径诊断不一致。Console 还将明确未受理的 evolution_source_unconfigured 当作结果未知，错误保留恢复中的请求。

同步路径保持 HTTP 503 并传出 source_unavailable、history_limit_exceeded 或 invalid_track_coverage。Console 识别来源未配置并清理待恢复提交，允许修正后重新执行。原先遇到断网或受理结果不明时仍可用原请求键恢复。

```text
go test ./internal/transport ./internal/task ./internal/adapter/yi -count=1
TestEvolutionSourceFailurePreservesCode PASS
```

定向 ESLint、Vue 类型检查与 Go vet 另行复验。部署后浏览器交互待验收。
