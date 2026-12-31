import { createApp } from 'vue'
import Antd from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '@/assets/styles/utilities.scss'

import App from './App.vue'
import { createAppPinia } from '@/stores'
import { createAppRouter } from '@/router'
import { installGuards } from '@/router/guards'
import { i18n } from '@/locales'
import { installDirectives } from '@/directives'
import { createApiClient } from '@/api/client'
import { makeAuthApi } from '@/api/auth'
import { makeMeApi } from '@/api/me'
import { makeUserApi } from '@/api/user'
import { makeRoleApi } from '@/api/role'
import { makeMenuApi } from '@/api/menu'
import { makePermissionApi } from '@/api/permission'
import { makeAuditApi } from '@/api/audit'
import { makeSshKeyApi } from '@/api/credentials/ssh-key'
import { makeKubeconfigApi } from '@/api/credentials/kubeconfig'
import { makeCloudKeyApi } from '@/api/credentials/cloud-key'
import { makeGitRepoApi } from '@/api/credentials/git-repo'
import { makeClusterApi } from '@/api/k8s/cluster'
import { makeK8sNamespaceApi } from '@/api/k8s/namespace'
import { makeK8sNodeApi } from '@/api/k8s/node'
import { makeK8sEventApi } from '@/api/k8s/event'
import { makeWorkloadApi } from '@/api/k8s/workload'
import { makeK8sNetworkApi } from '@/api/k8s/network'
import { createK8sStorageApi } from '@/api/k8s/storage'
import { makeConfigMapApi } from '@/api/k8s/configmap'
import { makeSecretApi } from '@/api/k8s/secret'
import { makeYamlApi } from '@/api/k8s/yaml'
import { makeAppsRepoApi } from '@/api/apps/repo'
import { makeAppsApplicationApi } from '@/api/apps/application'
import { makeAppsReleaseApi } from '@/api/apps/release'
import { makeAssetsAccountApi } from '@/api/assets/account'
import { makeAssetsScopeApi } from '@/api/assets/scope'
import { makeUserGroupApi } from '@/api/user-group'
import { makeDataPolicyApi } from '@/api/data-policy'
import { makeAssetsResourceApi } from '@/api/assets/resource'
import { makeAssetsHistoryApi } from '@/api/assets/history'
import { makeAssetsSyncApi } from '@/api/assets/sync'
import { makeAssetsSearchApi } from '@/api/assets/search'
import { makeAssetsOverviewApi } from '@/api/assets/overview'
import { makeDockerHostApi } from '@/api/docker/host'
import { makeDockerImageApi } from '@/api/docker/image'
import { makeDockerContainerApi } from '@/api/docker/container'
import { makeDockerComposeAppApi } from '@/api/docker/compose-app'
import { useAuthStore } from '@/stores/auth'
import { installAuthTabSync } from '@/stores/auth-sync'
import { useMenuStore } from '@/stores/menu'
import { useAppStore } from '@/stores/app'

const app = createApp(App)
const pinia = createAppPinia()
app.use(pinia)
app.use(Antd)
app.use(i18n)

const router = createAppRouter()

function logout() {
  useAuthStore().reset()
  useMenuStore().reset()
  router.push('/login')
}

const client = createApiClient({
  baseURL: import.meta.env.VITE_API_BASE_URL,
  onLogout: logout,
  getLocale: () => useAppStore().locale
})
// Follow token rotation and sign-out performed in other tabs.
installAuthTabSync({ onSignedOut: logout })

const authApi = makeAuthApi(client)
const meApi = makeMeApi(client)
app.provide('authApi', authApi)
app.provide('meApi', meApi)
app.provide('userApi', makeUserApi(client))
app.provide('roleApi', makeRoleApi(client))
app.provide('userGroupApi', makeUserGroupApi(client))
app.provide('dataPolicyApi', makeDataPolicyApi(client))
app.provide('menuApi', makeMenuApi(client))
app.provide('permissionApi', makePermissionApi(client))
app.provide('auditApi', makeAuditApi(client))
app.provide('sshKeyApi', makeSshKeyApi(client))
app.provide('kubeconfigApi', makeKubeconfigApi(client))
app.provide('cloudKeyApi', makeCloudKeyApi(client))
app.provide('gitRepoApi', makeGitRepoApi(client))
app.provide('clusterApi', makeClusterApi(client))
app.provide('k8sNsApi', makeK8sNamespaceApi(client))
app.provide('k8sNodeApi', makeK8sNodeApi(client))
app.provide('k8sEventApi', makeK8sEventApi(client))
app.provide('workloadApi', makeWorkloadApi(client))
app.provide('k8sNetworkApi', makeK8sNetworkApi(client))
app.provide('k8sStorageApi', createK8sStorageApi(client))
app.provide('configMapApi', makeConfigMapApi(client))
app.provide('secretApi', makeSecretApi(client))
app.provide('yamlApi', makeYamlApi(client))
app.provide('appsRepoApi', makeAppsRepoApi(client))
app.provide('appsApplicationApi', makeAppsApplicationApi(client))
app.provide('appsReleaseApi', makeAppsReleaseApi(client))
app.provide('assetsAccountApi', makeAssetsAccountApi(client))
app.provide('assetsResourceApi', makeAssetsResourceApi(client))
app.provide('assetsHistoryApi', makeAssetsHistoryApi(client))
app.provide('assetsSyncApi', makeAssetsSyncApi(client))
app.provide('assetsScopeApi', makeAssetsScopeApi(client))
app.provide('assetsSearchApi', makeAssetsSearchApi(client))
app.provide('assetsOverviewApi', makeAssetsOverviewApi(client))
app.provide('dockerHostApi', makeDockerHostApi(client))
app.provide('dockerImageApi', makeDockerImageApi(client))
app.provide('dockerContainerApi', makeDockerContainerApi(client))
app.provide('dockerComposeAppApi', makeDockerComposeAppApi(client))

installGuards(router, meApi)
app.use(router)
installDirectives(app)

app.mount('#app')
