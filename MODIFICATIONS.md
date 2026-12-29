# PanShu Core 修改记录

PanShu 贡献者在 2026 年修改了本发行版。提供多集群运维、GPU/NPU 监控和模型推理服务 API。 本次整理了品牌拼写、许可索引与镜像内的声明文件。

下列路径相对本仓库基线 `3e0493a1c5e1c4413a7b77e8b408d428220ed929` 已有修改（v1.8.0 整理时）。 这里只列基线中存在且当前仍保留的修改文件。新增、删除和第三方 vendor 依赖的变更可用 `git diff --no-renames --name-status 3e0493a1c` 核对。数据文件及锁文件的变更在此单列记录，避免破坏格式。

- `.github/upstream-workflows/e2e-test.yml`
- `README.md`
- `README_zh.md`
- `build/ks-apiserver/Dockerfile`
- `build/ks-controller-manager/Dockerfile`
- `cmd/controller-manager/app/controllers.go`
- `cmd/controller-manager/app/server.go`
- `cmd/ks-apiserver/apiserver.go`
- `cmd/ks-apiserver/app/options/options.go`
- `config/ks-core/Chart.yaml`
- `config/ks-core/templates/ks-apiserver.yml`
- `config/ks-core/templates/ks-console-config.yml`
- `config/ks-core/templates/ks-controller-manager.yaml`
- `config/ks-core/templates/kubesphere-config.yaml`
- `config/ks-core/values.yaml`
- `go.mod`
- `go.sum`
- `hack/lib/golang.sh`
- `pkg/apiserver/apiserver.go`
- `pkg/apiserver/auditing/types.go`
- `pkg/apiserver/authentication/identityprovider/aliyunidaas/idaas_test.go`
- `pkg/apiserver/authentication/identityprovider/generic_provider.go`
- `pkg/apiserver/authentication/identityprovider/github/github_test.go`
- `pkg/apiserver/authentication/identityprovider/gitlab/gitlab_test.go`
- `pkg/apiserver/authentication/identityprovider/oidc/oidc_test.go`
- `pkg/apiserver/authorization/rbac/rbac.go`
- `pkg/apiserver/authorization/rbac/rbac_test.go`
- `pkg/apiserver/config/config.go`
- `pkg/apiserver/config/config_test.go`
- `pkg/apiserver/filters/authorization.go`
- `pkg/apiserver/filters/multicluster.go`
- `pkg/constants/constants.go`
- `pkg/controller/alerting/clusterrulegroup_controller.go`
- `pkg/controller/alerting/globalrulegroup_controller.go`
- `pkg/controller/alerting/rulegroup_controller.go`
- `pkg/controller/application/application_controller.go`
- `pkg/controller/application/application_suit_test.go`
- `pkg/controller/application/status.go`
- `pkg/controller/cluster/cluster_controller.go`
- `pkg/controller/cluster/cluster_webhook.go`
- `pkg/controller/cluster/join.go`
- `pkg/controller/cluster/unjoin.go`
- `pkg/controller/clusterrolebinding/clusterrolebinding_controller.go`
- `pkg/controller/helm/helm_controller_test.go`
- `pkg/controller/namespace/namespace_controller_suite_test.go`
- `pkg/controller/network/webhooks/default.go`
- `pkg/controller/network/webhooks/storageclass_accessor.go`
- `pkg/controller/network/webhooks/validator.go`
- `pkg/controller/notification/notification_controller.go`
- `pkg/controller/notification/notification_controller_test.go`
- `pkg/controller/openpitrix/helmapplication/helm_application_controller_suite_test.go`
- `pkg/controller/openpitrix/helmcategory/helm_category_controller.go`
- `pkg/controller/openpitrix/helmcategory/helm_category_controller_suite_test.go`
- `pkg/controller/openpitrix/helmrepo/helm_repo_controller.go`
- `pkg/controller/openpitrix/helmrepo/helm_repo_controller_suite_test.go`
- `pkg/controller/quota/resourcequota_controller.go`
- `pkg/controller/quota/resourcequota_webhook.go`
- `pkg/controller/serviceaccount/serviceaccount_controller_test.go`
- `pkg/controller/user/user_webhook.go`
- `pkg/controller/workspace/workspace_controller_suite_test.go`
- `pkg/controller/workspacerole/workspacerole_controller_suite_test.go`
- `pkg/controller/workspacerolebinding/workspacerolebinding_controller_suite_test.go`
- `pkg/controller/workspacetemplate/workspacetemplate_controller_test.go`
- `pkg/kapis/cluster/v1alpha1/handler.go`
- `pkg/kapis/cluster/v1alpha1/handler_test.go`
- `pkg/kapis/cluster/v1alpha1/register.go`
- `pkg/kapis/generic/generic_test.go`
- `pkg/kapis/monitoring/v1alpha3/handler.go`
- `pkg/kapis/monitoring/v1alpha3/helper.go`
- `pkg/kapis/monitoring/v1alpha3/register.go`
- `pkg/kapis/resources/v1alpha3/handler.go`
- `pkg/kapis/resources/v1alpha3/handler_test.go`
- `pkg/kapis/servicemesh/metrics/v1alpha2/handler.go`
- `pkg/kapis/servicemesh/metrics/v1alpha2/handler_test.go`
- `pkg/models/alerting/rules/ruler.go`
- `pkg/models/components/components.go`
- `pkg/models/components/components_test.go`
- `pkg/models/devops/s2ibinary_handler.go`
- `pkg/models/gateway/gateway.go`
- `pkg/models/gateway/gateway_test.go`
- `pkg/models/monitoring/monitoring.go`
- `pkg/models/monitoring/named_metrics.go`
- `pkg/models/registries/image.go`
- `pkg/models/registries/registries.go`
- `pkg/models/registries/registry_client.go`
- `pkg/models/resources/v1alpha2/resource/resource_test.go`
- `pkg/models/resources/v1alpha3/clusterdashboard/clusterdashboard_test.go`
- `pkg/models/resources/v1alpha3/dashboard/dashboard_test.go`
- `pkg/models/resources/v1alpha3/interface.go`
- `pkg/models/resources/v1alpha3/interface_test.go`
- `pkg/models/resources/v1alpha3/node/nodes.go`
- `pkg/models/resources/v1alpha3/node/nodes_test.go`
- `pkg/models/resources/v1beta1/interface.go`
- `pkg/models/tenant/tenent_test.go`
- `pkg/models/terminal/terminal.go`
- `pkg/simple/client/auditing/elasticsearch/elasticsearch_test.go`
- `pkg/simple/client/es/testdata/es7_search_200.json`
- `pkg/simple/client/es/testdata/es7_search_200_result.json`
- `pkg/simple/client/events/elasticsearch/elasticsearch_test.go`
- `pkg/simple/client/logging/elasticsearch/testdata/es6_get_current_stats_200.json`
- `pkg/simple/client/logging/elasticsearch/testdata/es7_count_logs_by_interval_200.json`
- `pkg/simple/client/logging/elasticsearch/testdata/es7_get_current_stats_200.json`
- `pkg/simple/client/logging/elasticsearch/testdata/es7_search_logs_200.json`
- `pkg/simple/client/logging/elasticsearch/testdata/es7_search_logs_200_result.json`
- `pkg/simple/client/monitoring/prometheus/prometheus.go`
- `pkg/simple/client/monitoring/prometheus/promql.go`
- `pkg/simple/client/monitoring/prometheus/promql_test.go`
- `pkg/simple/client/monitoring/prometheus/testdata/promqls.go`
- `pkg/simple/client/multicluster/options.go`
- `pkg/simple/client/openpitrix/helmwrapper/post_renderer_kustomize.go`
- `pkg/simple/client/openpitrix/helmwrapper/rest_client_getter.go`
- `pkg/utils/term/term.go`
- `pkg/version/version.go`
- `staging/src/kubesphere.io/api/alerting/v2beta1/rulegroup_webhook.go`
- `staging/src/kubesphere.io/api/go.mod`
- `staging/src/kubesphere.io/api/go.sum`
- `staging/src/kubesphere.io/client-go/go.mod`
- `staging/src/kubesphere.io/client-go/go.sum`
- `staging/src/kubesphere.io/utils/go.mod`
- `staging/src/kubesphere.io/utils/go.sum`
- `test/e2e/quick.go`

2026 年发布准备：归档上游 CI 工作流，更新初始账号、控制台公共参数和安装提示。详见 [RELEASE.md](RELEASE.md)。

## v1.8.1 许可说明准备

对[清单](LICENSING.md)中的原创实现增加单独许可标记，保留上游文本和既有授权。本说明不改变已发布的 v1.8.0。

## PanShu 公开前安全复核（2026）

测试夹具移除静态密钥，S3 不再自带示例凭据，内置控制台客户端支持服务端 Secret。
