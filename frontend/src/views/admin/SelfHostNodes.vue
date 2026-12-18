<template>
  <div class="list-container admin-selfhost-nodes">
    <el-card class="list-card" shadow="never">
      <template #header>
        <div class="card-header">
          <div class="header-title">
            <span class="title-text">自建节点</span>
            <el-tag v-if="selfHostPagination.total" type="info" round size="small" class="count-tag">{{ selfHostPagination.total }}</el-tag>
          </div>
          <div class="header-actions" v-if="!isMobile">
            <el-button type="primary" @click="openVpsDialog">
              <el-icon><Promotion /></el-icon>VPS自动搭建
            </el-button>
            <el-button type="warning" plain @click="openManualDialog">
              <el-icon><DocumentCopy /></el-icon>手动搭建
            </el-button>
            <el-dropdown trigger="click" @command="onBatchCommand" :disabled="!selectedSelfHost.length">
              <el-button type="danger" plain :disabled="!selectedSelfHost.length">
                <el-icon><Operation /></el-icon>批量操作<el-icon><ArrowDown /></el-icon>
              </el-button>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item command="reset">批量重置UUID</el-dropdown-item>
                  <el-dropdown-item command="change-password">批量改密码</el-dropdown-item>
                  <el-dropdown-item command="change-port">批量改端口（随机）</el-dropdown-item>
                  <el-dropdown-item command="traffic-limit" divided>批量设置流量配额</el-dropdown-item>
                  <el-dropdown-item command="reset-traffic">批量清零流量</el-dropdown-item>
                  <el-dropdown-item command="enable" divided>批量启用</el-dropdown-item>
                  <el-dropdown-item command="disable">批量禁用</el-dropdown-item>
                  <el-dropdown-item command="delete" divided class="danger-menu-item">批量删除</el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
            <el-button @click="loadSelfHostNodes" :loading="selfHostLoading">
              <el-icon><Refresh /></el-icon>刷新
            </el-button>
          </div>
          <div class="header-actions mobile" v-else>
            <el-button type="primary" circle @click="openVpsDialog" size="small" title="VPS自动搭建">
              <el-icon><Promotion /></el-icon>
            </el-button>
            <el-button type="warning" plain circle @click="openManualDialog" size="small" title="手动搭建">
              <el-icon><DocumentCopy /></el-icon>
            </el-button>
            <el-button circle @click="loadSelfHostNodes" size="small" :loading="selfHostLoading">
              <el-icon><Refresh /></el-icon>
            </el-button>
          </div>
        </div>
      </template>
      <el-tabs v-model="activeTab" class="selfhost-tabs">
        <el-tab-pane name="nodes">
          <template #label>
            自建节点<el-tag v-if="selfHostPagination.total" size="small" type="info" round effect="plain" class="tab-count">{{ selfHostPagination.total }}</el-tag>
          </template>
      <!-- 搜索：节点名 / 域名 / VPS 地址 / 协议（与其它管理列表同款） -->
      <div class="list-filter-bar">
        <el-input
          v-model="selfHostSearch"
          placeholder="搜索节点名 / 域名 / VPS 地址 / 协议"
          clearable
          class="list-search-input"
          @keyup.enter="applySelfHostSearch"
          @clear="applySelfHostSearch"
        >
          <template #prefix><el-icon><Search /></el-icon></template>
        </el-input>
        <el-button type="primary" @click="applySelfHostSearch">
          <el-icon><Search /></el-icon>查询
        </el-button>
        <el-button @click="resetSelfHostSearch">
          <el-icon><RefreshLeft /></el-icon>重置
        </el-button>
      </div>
      <div class="batch-toolbar" v-if="selfHostNodes.length">
        <el-checkbox
          :model-value="selfHostNodes.length > 0 && selectedSelfHost.length === selfHostNodes.length"
          :indeterminate="selectedSelfHost.length > 0 && selectedSelfHost.length < selfHostNodes.length"
          @change="toggleSelectAll"
        >全选 ({{ selectedSelfHost.length }}/{{ selfHostNodes.length }})</el-checkbox>
        <el-button v-if="selectedSelfHost.length" size="small" text bg type="danger" @click="onBatchCommand('delete')">删除所选</el-button>
        <el-button v-if="selectedSelfHost.length" size="small" text bg type="primary" @click="onBatchCommand('change-port')">随机改端口</el-button>
        <el-button v-if="selectedSelfHost.length" size="small" text bg @click="onBatchCommand('reset-traffic')">清零流量</el-button>
      </div>
      <div class="content-view" v-loading="selfHostLoading">
        <el-alert
          title="自建节点 = 在您的 VPS 上自动部署代理节点。方式一：填写 VPS 的 IP/SSH端口/root密码 全自动搭建；方式二：复制安装命令到 VPS 手动执行。节点通过心跳维护在线状态，支持远程重置/改密码/改端口/重装。"
          type="info"
          :closable="false"
          show-icon
          class="selfhost-guide"
        />

        <el-empty v-if="!selfHostLoading && selfHostNodes.length === 0" description="暂无自建节点，点击右上角「VPS自动搭建」创建" :image-size="100" />
        <div v-else class="mobile-table-hint mobile-only">表格列较多，可左右滑动查看完整信息</div>
        <el-table
          v-if="selfHostNodes.length > 0"
          ref="selfHostTableRef"
          :data="selfHostNodes"
          v-loading="selfHostLoading"
          class="data-table selfhost-table"
          row-key="id"
          @selection-change="onSelfHostSelectionChange"
        >
          <el-table-column type="selection" width="44" />
          <el-table-column label="节点" min-width="180">
            <template #default="{ row }">
              <div class="node-name-cell">
                <span class="node-name-text">{{ row.name || '-' }}</span>
                <span class="node-name-tags">
                  <el-tag size="small" effect="plain">{{ row.protocol_display || row.protocol || '-' }}</el-tag>
                  <el-tag v-if="row.deploy_mode === 'multi'" size="small" type="info" effect="plain">多协议</el-tag>
                </span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="92" align="center">
            <template #default="{ row }">
              <el-tag size="small" :type="selfHostStatusTypeMap[row.status] || 'info'" effect="light">{{ selfHostStatusMap[row.status] || row.status }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="启用" width="70" align="center">
            <template #default="{ row }">
              <el-tag size="small" :type="row.is_active ? 'success' : 'danger'" effect="plain">{{ row.is_active ? '是' : '否' }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="服务器" min-width="170" show-overflow-tooltip>
            <template #default="{ row }">
              <span>{{ row.domain || row.ssh_host || '-' }}</span>
              <span v-if="row.port" class="sub-text">:{{ row.port }}</span>
            </template>
          </el-table-column>
          <el-table-column label="流量 ↑/↓" width="150">
            <template #default="{ row }">
              <span class="traffic-inline">{{ formatBytes(row.traffic_up) }} / {{ formatBytes(row.traffic_down) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="最近心跳" width="145">
            <template #default="{ row }">
              <span :class="{ 'sub-text': !row.last_heartbeat_at }">{{ formatTime(row.last_heartbeat_at) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="170" fixed="right">
            <template #default="{ row }">
              <el-button size="small" type="primary" plain @click="openSelfHostLink(row)">链接</el-button>
              <el-dropdown trigger="click" @command="(cmd) => onSelfHostManage(row, cmd)">
                <el-button size="small" text bg :loading="managingSelfHostId === row.id">
                  管理<el-icon><ArrowDown /></el-icon>
                </el-button>
                <template #dropdown>
                  <el-dropdown-menu>
                    <template v-if="row.ssh_host">
                      <el-dropdown-item command="status">查看远程状态</el-dropdown-item>
                      <el-dropdown-item command="reset" divided>重置节点（重新生成UUID）</el-dropdown-item>
                      <el-dropdown-item command="change-password">更改密码</el-dropdown-item>
                      <el-dropdown-item command="change-port">更改端口</el-dropdown-item>
                      <el-dropdown-item command="reinstall" divided class="danger-menu-item">重新搭建</el-dropdown-item>
                      <el-dropdown-item divided command="traffic-limit">设置流量配额</el-dropdown-item>
                      <el-dropdown-item command="reset-traffic">清零流量</el-dropdown-item>
                      <el-dropdown-item command="update-ssh">更新SSH凭据</el-dropdown-item>
                    </template>
                    <template v-else>
                      <el-dropdown-item command="update-ssh">配置SSH凭据（转为远程管理）</el-dropdown-item>
                      <el-dropdown-item command="traffic-limit" divided>设置流量配额</el-dropdown-item>
                      <el-dropdown-item command="reset-traffic">清零流量</el-dropdown-item>
                    </template>
                  </el-dropdown-menu>
                </template>
              </el-dropdown>
            </template>
          </el-table-column>
          <el-table-column type="expand" width="1">
            <template #default="{ row }">
              <div class="selfhost-expand">
                <div class="expand-grid">
                  <div class="expand-item"><span class="detail-label">服务器</span><span class="detail-value">{{ row.ssh_host || row.domain || '-' }}<template v-if="row.ssh_port">:{{ row.ssh_port }}</template></span></div>
                  <div class="expand-item"><span class="detail-label">监听端口</span><span class="detail-value">{{ row.port || '-' }}</span></div>
                  <div class="expand-item"><span class="detail-label">SSH</span><span class="detail-value">{{ row.ssh_host ? (row.ssh_user || 'root') + '@' + row.ssh_host + ':' + (row.ssh_port || 22) : '手动模式' }}</span></div>
                  <div class="expand-item"><span class="detail-label">创建时间</span><span class="detail-value">{{ formatTime(row.created_at) }}</span></div>
                </div>
                <div v-if="row.traffic_limit_enabled" class="traffic-limit-bar">
                  <div class="traffic-limit-head">
                    <span class="detail-label">节点流量配额</span>
                    <span class="detail-value">{{ formatBytes(row.traffic_up + row.traffic_down) }} / {{ formatBytes(row.traffic_limit_bytes) }}</span>
                  </div>
                  <el-progress :percentage="trafficPercent(row)" :color="trafficColor(row)" :stroke-width="8" />
                  <div class="traffic-limit-tip">已用 {{ trafficPercent(row) }}%，超过 100% 将自动屏蔽</div>
                </div>
                <div v-if="row.assignments && row.assignments.length" class="assignments-section">
                  <div class="assignments-head">
                    <span class="detail-label">分配客户</span>
                    <el-button size="small" text bg @click="loadAssignments(row)">刷新</el-button>
                  </div>
                  <div v-for="a in row.assignments" :key="a.user_id" class="assignment-row">
                    <div class="assignment-user">
                      <span class="assignment-name">{{ a.username }}</span>
                      <span class="assignment-email">{{ a.email }}</span>
                    </div>
                    <div class="assignment-quota">
                      <template v-if="a.traffic_limit_enabled">
                        <el-progress :percentage="assignmentPercent(a)" :color="trafficColor(a)" :stroke-width="6" class="assignment-progress" />
                        <span class="assignment-quota-text">{{ formatBytes(a.traffic_used) }} / {{ formatBytes(a.traffic_limit_bytes) }}</span>
                      </template>
                      <span v-else class="assignment-noquota">无限流量</span>
                    </div>
                    <el-button size="small" link type="primary" @click="setAssignmentQuota(row, a)">设配额</el-button>
                  </div>
                </div>
              </div>
            </template>
          </el-table-column>
        </el-table>
        <!-- 分页（与其它管理页一致的公共组件） -->
        <div class="pagination-wrapper" v-if="selfHostPagination.total > 0">
          <PaginationBar
            v-model:current-page="selfHostPagination.page"
            v-model:page-size="selfHostPagination.size"
            :total="selfHostPagination.total"
            :page-sizes="[10, 20, 50, 100]"
            background
            @current-change="handleSelfHostPageChange"
            @size-change="handleSelfHostSizeChange"
          />
        </div>
        </div>
        </el-tab-pane>

        <el-tab-pane name="vps">
          <template #label>
            已保存的 VPS<el-tag v-if="savedVpsList.length" size="small" type="info" round effect="plain" class="tab-count">{{ savedVpsList.length }}</el-tag>
          </template>
          <div class="saved-vps-toolbar">
            <span class="saved-vps-dialog-tip">这些 VPS 用「一键重搭」可复用上次的域名与协议；「编辑」可改名称/域名/协议/SSH；「删除」可移除该 VPS 的保存档案。</span>
            <div class="saved-vps-toolbar-actions">
              <el-checkbox
                :model-value="allSavedVpsSelected"
                :indeterminate="selectedSavedVpsRows.length > 0 && !allSavedVpsSelected"
                @change="toggleAllSavedVps"
              >全选 ({{ selectedSavedVpsRows.length }}/{{ savedVpsPaged.length }})</el-checkbox>
              <el-button v-if="selectedSavedVpsRows.length" size="small" text bg type="danger" @click="openBatchDeleteSavedVps">删除所选 ({{ selectedSavedVpsRows.length }})</el-button>
              <el-button size="small" text bg @click="loadSavedVps" :loading="savedVpsLoading">
                <el-icon><Refresh /></el-icon>刷新
              </el-button>
            </div>
          </div>
          <!-- 桌面：表格 -->
          <el-table
            v-if="!isMobile"
            :data="savedVpsPaged"
            v-loading="savedVpsLoading"
            class="data-table"
            empty-text="暂无已保存的 VPS"
          >
            <el-table-column width="46" align="center">
              <template #default="{ row }">
                <el-checkbox :model-value="isSavedVpsSelected(row)" @change="(v) => toggleSavedVpsRow(row, v)" />
              </template>
            </el-table-column>
            <el-table-column label="VPS 地址" min-width="170">
              <template #default="{ row }">
                <span class="vps-address">{{ row.ssh_host }}<span v-if="row.ssh_port !== 22" class="sub-text">:{{ row.ssh_port }}</span></span>
                <span class="sub-text"> · {{ row.ssh_user || 'root' }}</span>
              </template>
            </el-table-column>
            <el-table-column prop="domain" label="域名" min-width="150" show-overflow-tooltip>
              <template #default="{ row }"><span :class="{ 'sub-text': !row.domain }">{{ row.domain || '—' }}</span></template>
            </el-table-column>
            <el-table-column label="协议" min-width="150" show-overflow-tooltip>
              <template #default="{ row }">{{ formatVpsProtocols(row) }}</template>
            </el-table-column>
            <el-table-column label="节点数" width="86" align="center">
              <template #default="{ row }">{{ row.node_count || 0 }}</template>
            </el-table-column>
            <el-table-column label="凭据" width="96" align="center">
              <template #default="{ row }">
                <el-tag size="small" :type="row.has_password ? 'success' : 'warning'" effect="plain">{{ row.has_password ? '已存密码' : '需输密码' }}</el-tag>
              </template>
            </el-table-column>
            <el-table-column label="操作" width="300" fixed="right">
              <template #default="{ row }">
                <el-button size="small" type="primary" plain :loading="redeployingVpsKey === row.key" @click="redeploySavedVps(row)">一键重搭</el-button>
                <el-button size="small" plain @click="editSavedVps(row)">编辑</el-button>
                <el-button size="small" text bg @click="jumpToVpsNodes(row)">节点</el-button>
                <el-button size="small" type="danger" plain @click="openDeleteSavedVps(row)">删除</el-button>
              </template>
            </el-table-column>
          </el-table>
          <!-- 移动端：卡片 -->
          <div v-else class="saved-vps-mobile-list">
            <el-empty v-if="!savedVpsList.length" description="暂无已保存的 VPS" :image-size="80" />
            <div v-for="row in savedVpsPaged" :key="row.key" class="saved-vps-mobile-card">
              <div class="saved-vps-mobile-head">
                <el-checkbox :model-value="isSavedVpsSelected(row)" @change="(v) => toggleSavedVpsRow(row, v)" />
                <span class="vps-address">{{ row.ssh_host }}<span v-if="row.ssh_port !== 22">:{{ row.ssh_port }}</span></span>
                <el-tag size="small" :type="row.has_password ? 'success' : 'warning'" effect="plain">{{ row.has_password ? '已存密码' : '需输密码' }}</el-tag>
              </div>
              <div class="saved-vps-mobile-meta">
                <span>域名：{{ row.domain || '—' }}</span>
                <span>协议：{{ formatVpsProtocols(row) }}</span>
                <span>节点数：{{ row.node_count || 0 }}</span>
              </div>
              <div class="saved-vps-mobile-actions">
                <el-button size="small" type="primary" plain :loading="redeployingVpsKey === row.key" @click="redeploySavedVps(row)">一键重搭</el-button>
                <el-button size="small" plain @click="editSavedVps(row)">编辑</el-button>
                <el-button size="small" text bg @click="jumpToVpsNodes(row)">节点</el-button>
                <el-button size="small" type="danger" plain @click="openDeleteSavedVps(row)">删除</el-button>
              </div>
            </div>
          </div>
          <!-- 前端分页（接口一次返回全部） -->
          <div class="pagination-wrapper" v-if="savedVpsList.length > savedVpsPage.size">
            <PaginationBar
              v-model:current-page="savedVpsPage.page"
              v-model:page-size="savedVpsPage.size"
              :total="savedVpsList.length"
              :page-sizes="[10, 20, 50]"
              background
            />
          </div>
        </el-tab-pane>
      </el-tabs>
    </el-card>

    <!-- VPS 自动搭建弹窗 -->
    <el-dialog
      v-model="showVpsDialog"
      :title="vpsMode === 'domain' ? '域名多协议全自动搭建' : 'VPS 全自动搭建'"
      width="560px"
      class="selfhost-dialog"
      :close-on-click-modal="false"
    >
      <el-alert
        :title="vpsMode === 'domain'
          ? '填写 VPS 信息 + 域名（域名需已解析到 VPS）。系统将自动申请 TLS 证书并部署多协议节点（VLESS+WS+TLS / VLESS+Reality / Trojan+WS+TLS / Shadowsocks），全部回传面板。'
          : '填写 VPS 的 IP/域名、SSH 端口与 root 密码，系统将 SSH 全自动部署 sing-box 并回传节点，无需手动执行命令。'"
        :type="vpsMode === 'domain' ? 'warning' : 'success'"
        :closable="false"
        show-icon
        class="mb-3"
      />
      <div class="saved-vps-section mb-3" v-if="savedVpsList.length > 0">
        <div class="saved-vps-head">
          <span class="saved-vps-label"><el-icon><Connection /></el-icon> 已搭建过的 VPS</span>
          <el-button size="small" text bg @click="loadSavedVps">
            <el-icon><Refresh /></el-icon>刷新
          </el-button>
        </div>
        <el-select
          v-model="selectedSavedVps"
          placeholder="选择已保存的 VPS，自动填充 SSH 信息（免输密码）"
          filterable
          clearable
          class="full-width-control"
          @change="applySavedVps"
        >
          <el-option
            v-for="v in savedVpsList"
            :key="v.key"
            :label="`${v.ssh_host}${v.ssh_port !== 22 ? ':' + v.ssh_port : ''}（${v.node_name || '历史节点'}${v.has_password ? ' · 已存密码' : ''}）`"
            :value="v.key"
          />
        </el-select>
        <div class="form-tip" v-if="selectedSavedVps">
          已选择「{{ selectedVpsName }}」，SSH 信息已自动填充{{ savedSelectedHasPassword ? '，密码使用已保存的凭据' : '，请手动输入密码' }}
        </div>
      </div>

      <div class="vps-mode-switch mb-3">
        <el-radio-group v-model="vpsMode">
          <el-radio-button value="single">单协议搭建</el-radio-button>
          <el-radio-button value="domain">域名多协议搭建</el-radio-button>
        </el-radio-group>
      </div>
      <el-form :model="vpsForm" label-position="top" class="vps-form">
        <el-form-item label="节点名称" required>
          <el-input v-model="vpsForm.name" placeholder="如: 我的东京VPS" maxlength="50" />
        </el-form-item>
        <template v-if="vpsMode === 'domain'">
          <el-form-item label="域名（需已解析到本 VPS）">
            <el-input v-model="vpsForm.domain" placeholder="如: example.com" />
            <div class="form-tip">留空则跳过 TLS 证书（只部署无域名协议）</div>
          </el-form-item>
          <el-form-item label="证书邮箱（acme）">
            <el-input v-model="vpsForm.email" placeholder="如: admin@example.com" />
          </el-form-item>
          <el-form-item label="选择协议（可多选）">
            <el-checkbox-group v-model="vpsForm.protocols">
              <el-checkbox value="vless-ws">VLESS + WS + TLS</el-checkbox>
              <el-checkbox value="vmess-ws">VMess + WS + TLS</el-checkbox>
              <el-checkbox value="vless-reality">VLESS + Reality</el-checkbox>
              <el-checkbox value="vless-reality-grpc">VLESS + Reality + gRPC</el-checkbox>
              <el-checkbox value="vless-reality-xhttp">VLESS + Reality + XHTTP</el-checkbox>
              <el-checkbox value="vless-grpc-tls">VLESS + gRPC + TLS</el-checkbox>
              <el-checkbox value="vless-tcp-tls">VLESS + TCP + TLS + Vision</el-checkbox>
              <el-checkbox value="trojan-tcp-tls">Trojan + TCP + TLS</el-checkbox>
              <el-checkbox value="trojan-ws">Trojan + WS + TLS</el-checkbox>
              <el-checkbox value="trojan-grpc-tls">Trojan + gRPC + TLS</el-checkbox>
              <el-checkbox value="anytls">AnyTLS</el-checkbox>
              <el-checkbox value="vmess-httpupgrade">VMess + HTTPUpgrade + TLS</el-checkbox>
              <el-checkbox value="hysteria2">Hysteria2</el-checkbox>
              <el-checkbox value="tuic">TUIC</el-checkbox>
              <el-checkbox value="ss">Shadowsocks</el-checkbox>
            </el-checkbox-group>
            <div class="form-tip">带 TLS 的协议需要域名（自动申请证书）；Reality 系列与 Shadowsocks 无域名也可用</div>
          </el-form-item>
        </template>
        <el-form-item v-else label="协议" required>
          <el-select v-model="vpsForm.protocol" class="full-width-control">
            <el-option label="VLESS + WebSocket（推荐）" value="vless-ws" />
            <el-option label="VMess + WebSocket" value="vmess-ws" />
            <el-option label="VLESS + Reality（防封锁强）" value="vless-reality" />
            <el-option label="Trojan + WebSocket" value="trojan-ws" />
            <el-option label="Shadowsocks" value="ss" />
          </el-select>
        </el-form-item>
        <el-form-item label="VPS IP / 域名" required>
          <el-input v-model="vpsForm.ssh_host" placeholder="如: 203.0.113.38 或 example.com" />
        </el-form-item>
        <div class="inline-fields-row">
          <el-form-item label="SSH 端口" class="flex-1">
            <el-input-number v-model="vpsForm.ssh_port" :min="1" :max="65535" controls-position="right" class="input-full" />
          </el-form-item>
          <el-form-item label="SSH 用户" class="flex-1">
            <el-input v-model="vpsForm.ssh_user" placeholder="root" />
          </el-form-item>
        </div>
        <el-form-item label="root 密码" required>
          <el-input v-model="vpsForm.ssh_pass" type="password" show-password placeholder="VPS root 密码（AES 加密存储，用于后续远程管理）" />
        </el-form-item>
      </el-form>
      <div class="subscription-tip">
        部署过程全自动：连接 SSH → 下载 sing-box → 申请证书（域名模式）→ 生成多协议 → 启动服务 → 批量回传。密码使用 SECRET_KEY 加密保存，仅用于节点管理。
      </div>
      <template #footer>
        <el-button :disabled="deployingVPS" @click="showVpsDialog = false">取消</el-button>
        <el-button type="primary" :loading="deployingVPS" :disabled="!vpsForm.name || !vpsForm.ssh_host || (!vpsForm.ssh_pass && !savedSelectedHasPassword)" @click="deploySelfHostVPSNode">
          一键自动搭建
        </el-button>
      </template>
    </el-dialog>

    <!-- 手动搭建弹窗 -->
    <el-dialog
      v-model="showManualDialog"
      title="手动搭建"
      width="560px"
      class="selfhost-dialog"
      :close-on-click-modal="false"
    >
      <template v-if="!manualNode">
        <el-alert
          title="生成一条安装命令，复制到您的 VPS 上执行（需要 root 权限）。脚本自动下载 sing-box、生成节点并回传。"
          type="info"
          :closable="false"
          show-icon
          class="mb-3"
        />
        <el-form :model="manualForm" label-position="top" class="vps-form">
          <el-form-item label="节点名称" required>
            <el-input v-model="manualForm.name" placeholder="如: 我的香港VPS" maxlength="50" />
          </el-form-item>
          <el-form-item label="协议" required>
            <el-select v-model="manualForm.protocol" class="full-width-control">
              <el-option label="VLESS + WebSocket（推荐）" value="vless-ws" />
              <el-option label="VMess + WebSocket" value="vmess-ws" />
              <el-option label="VLESS + Reality（防封锁强）" value="vless-reality" />
              <el-option label="Trojan + WebSocket" value="trojan-ws" />
              <el-option label="Shadowsocks" value="ss" />
            </el-select>
          </el-form-item>
        </el-form>
      </template>
      <template v-else>
        <el-alert
          title="复制以下命令到您的服务器执行（需要 root 权限）："
          type="warning"
          :closable="false"
          show-icon
          class="mb-3"
        />
        <div class="selfhost-cmd-box">
          <div class="selfhost-cmd-text">{{ manualNode.install_cmd }}</div>
          <el-button class="selfhost-copy-btn" type="primary" link @click="copyManualCmd">
            <el-icon><DocumentCopy /></el-icon>
          </el-button>
        </div>
        <div class="subscription-tip">
          执行完成后节点会自动回传并显示在列表中。安装令牌 30 分钟内有效。
        </div>
      </template>
      <template #footer>
        <el-button @click="showManualDialog = false">关闭</el-button>
        <el-button v-if="!manualNode" type="primary" :loading="creatingManual" :disabled="!manualForm.name" @click="createManualNode">
          生成安装命令
        </el-button>
      </template>
    </el-dialog>

    <!-- 删除已保存的 VPS 档案 -->
    <el-dialog
      v-model="showDeleteVpsDialog"
      title="删除已保存的 VPS"
      width="540px"
      class="selfhost-dialog"
      :close-on-click-modal="false"
    >
      <template v-if="deleteVpsTargets.length">
        <el-alert
          type="warning"
          :closable="false"
          show-icon
          class="mb-3"
          :title="`即将移除 ${deleteVpsTargets.length} 台已保存的 VPS`"
        />
        <div class="delete-vps-targets">
          <div v-for="t in deleteVpsTargets" :key="t.key" class="delete-vps-target-row">
            <span class="vps-address">{{ t.ssh_host }}<span v-if="t.ssh_port !== 22" class="sub-text">:{{ t.ssh_port }}</span></span>
            <span class="sub-text">{{ t.node_count || 0 }} 个自建节点</span>
          </div>
        </div>
        <el-checkbox v-model="deleteVpsNodes" class="mt-2">
          同时删除这些 VPS 上的自建节点（解除用户分配，节点将从订阅中消失）
        </el-checkbox>
        <div class="subscription-tip mt-2">
          <template v-if="!deleteVpsNodes">
            不勾选：仅清除保存的 SSH 凭据，档案从「已保存的 VPS」移除；节点保留并继续运行、心跳、在订阅中可用，但之后无法再用 SSH 远程管理/重搭。
          </template>
          <template v-else>
            勾选：将删除这些 VPS 上的全部自建节点（不可恢复），同时解除它们的用户分配并清除保存的 SSH 凭据。
          </template>
        </div>
      </template>
      <template #footer>
        <el-button :disabled="deletingVps" @click="showDeleteVpsDialog = false">取消</el-button>
        <el-button type="danger" :loading="deletingVps" @click="confirmDeleteSavedVps">确认删除</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup>
defineOptions({ name: 'AdminSelfHostNodes' })

import { ref, reactive, computed, onMounted, watch } from 'vue'
import { ElMessage, ElMessageBox } from '@/utils/elementPlusServices'
import { Promotion, DocumentCopy, Refresh, RefreshLeft, Search, Setting, Operation, ArrowDown, Connection, VideoPlay, Edit } from '@element-plus/icons-vue'
import { adminAPI } from '@/utils/api'
import { EMPTY_DASH, formatDateTimeSafe } from '@/utils/date'
import { formatFileSize, unwrapList, apiErrorMessage } from '@/utils/format'
import { copyToClipboard } from '@/utils/textSelection'
import { confirmAction } from '@/utils/confirmAction'
import { useMobile } from '@/composables/useMobile'
import PaginationBar from '@/components/PaginationBar.vue'

const isMobile = useMobile()
const selfHostNodes = ref([])
const selfHostLoading = ref(false)
const selfHostPagination = reactive({ page: 1, size: 10, total: 0 })

const selfHostStatusMap = { pending: '等待安装', online: '在线', offline: '离线', expired: '已过期', canceled: '已取消' }
const selfHostStatusTypeMap = { pending: 'warning', online: 'success', offline: 'danger', expired: 'info', canceled: 'info' }

const formatBytes = formatFileSize
const formatTime = (t) => {
  return formatDateTimeSafe(t, 'YYYY-MM-DD HH:mm', EMPTY_DASH)
}

// 搜索（与其他管理列表一致：后端过滤 + 重置回第一页）
const selfHostSearch = ref('')
const selfHostTableRef = ref(null)
const onSelfHostSelectionChange = (rows) => { selectedSelfHost.value = rows || [] }
const applySelfHostSearch = () => {
  selfHostPagination.page = 1
  loadSelfHostNodes()
}
const resetSelfHostSearch = () => {
  selfHostSearch.value = ''
  selfHostPagination.page = 1
  loadSelfHostNodes()
}

// 打开节点分享链接（与专线节点列表同一接口）
const openSelfHostLink = async (row) => {
  try {
    const res = await adminAPI.getCustomNodeLink(row.id)
    if (res.data?.success && res.data.data?.link) {
      ElMessageBox.alert(
        `<div style="word-break:break-all;font-family:monospace;font-size:12px;line-height:1.6">${res.data.data.link}</div>`,
        '节点链接',
        { dangerouslyUseHTMLString: true, confirmButtonText: '关闭' }
      )
    } else {
      ElMessage.warning(res.data?.data?.link || '暂时无法生成链接')
    }
  } catch (e) {
    ElMessage.error('获取链接失败')
  }
}

const loadSelfHostNodes = async () => {
  selfHostLoading.value = true
  try {
    const res = await adminAPI.getSelfHostNodes({
      page: selfHostPagination.page,
      page_size: selfHostPagination.size,
      q: selfHostSearch.value || undefined,
    })
    if (res.data?.success) {
      selfHostNodes.value = unwrapList(res)
      selfHostPagination.total = res.data.data?.total || 0
      // 并行加载每个节点的分配客户
      selfHostNodes.value.forEach(n => loadAssignments(n))
      // 翻页后清空选中，避免跨页误操作
      selectedSelfHost.value = []
    }
  } catch (e) {
    console.warn('加载自建节点失败', e)
  } finally {
    selfHostLoading.value = false
  }
}

// 分页事件（与其它管理页一致的公共组件回调）
const handleSelfHostPageChange = () => {
  loadSelfHostNodes()
}
const handleSelfHostSizeChange = (size) => {
  selfHostPagination.size = size
  selfHostPagination.page = 1
  loadSelfHostNodes()
}

// ===== 批量选择与操作 =====
const selectedSelfHost = ref([])
const isSelected = (n) => selectedSelfHost.value.some(x => x.id === n.id)
const toggleSelect = (n, v) => {
  if (v) {
    if (!isSelected(n)) selectedSelfHost.value.push(n)
  } else {
    selectedSelfHost.value = selectedSelfHost.value.filter(x => x.id !== n.id)
  }
}
const toggleSelectAll = (v) => {
  selectedSelfHost.value = v ? [...selfHostNodes.value] : []
}
const batchRunning = ref(false)
const onBatchCommand = async (action) => {
  if (!selectedSelfHost.value.length) return ElMessage.warning('请先选择节点')
  const ids = selectedSelfHost.value.map(n => n.id)
  const names = selectedSelfHost.value.slice(0, 3).map(n => n.name).join('、') + (selectedSelfHost.value.length > 3 ? ` 等${selectedSelfHost.value.length}个` : '')

  if (action === 'delete') {
    const ok = await confirmAction(`确认删除选中的 ${ids.length} 个自建节点「${names}」？此操作不可恢复。`)
    if (!ok) return
  } else if (action === 'change-password') {
    const { value } = await ElMessageBox.prompt('输入新的 UUID（密码），将应用到所有选中节点', '批量改密码', {
      inputPattern: /^[0-9a-fA-F-]{36}$/,
      inputErrorMessage: '请输入合法的 UUID（36位）'
    }).catch(() => ({}))
    if (!value) return
    await doBatch({ node_ids: ids, action, new_pass: value })
    return
  } else if (action === 'traffic-limit') {
    const { value } = await ElMessageBox.prompt(`输入流量配额（GB）应用到 ${ids.length} 个节点，0 关闭`, '批量设置配额', {
      inputValue: '100', inputPattern: /^\d+$/, inputErrorMessage: '请输入数字'
    }).catch(() => ({}))
    if (value === undefined) return
    const gb = parseInt(value, 10)
    await doBatch({ node_ids: ids, action, enabled: gb > 0, limit_bytes: gb * 1073741824 })
    return
  } else if (['reset', 'change-port', 'reset-traffic', 'enable', 'disable'].includes(action)) {
    const tip = { reset: '重置UUID', 'change-port': '随机改端口', 'reset-traffic': '清零流量', enable: '启用', disable: '禁用' }[action]
    const ok = await confirmAction(`确认对 ${ids.length} 个节点执行「${tip}」？`)
    if (!ok) return
    await doBatch({ node_ids: ids, action })
    return
  }
  await doBatch({ node_ids: ids, action })
}
const doBatch = async (payload) => {
  batchRunning.value = true
  try {
    const res = await adminAPI.selfHostBatchManage(payload)
    if (res.data?.success) {
      ElMessage.success(res.data.message || '批量操作完成')
      const failed = (res.data.data?.results || []).filter(r => !r.success)
      if (failed.length) {
        ElMessage.warning(`${failed.length} 个失败: ${failed[0].message || ''}`)
      }
      selectedSelfHost.value = []
      loadSelfHostNodes()
    } else {
      ElMessage.error(res.data?.message || '批量操作失败')
    }
  } catch (e) {
    ElMessage.error(apiErrorMessage(e, '批量操作失败'))
  } finally {
    batchRunning.value = false
  }
}

// ===== 分配客户与配额 =====
const loadAssignments = async (node) => {
  try {
    const res = await adminAPI.getCustomNodeUsers(node.id)
    if (res.data?.success) {
      node.assignments = res.data.data || []
    }
  } catch (e) {
    console.warn('加载分配客户失败', e)
  }
}
const assignmentPercent = (a) => {
  if (!a.traffic_limit_bytes) return 0
  const used = a.traffic_used || 0
  return Math.min(100, Math.round((used / a.traffic_limit_bytes) * 100))
}
const setAssignmentQuota = async (node, a) => {
  const { value } = await ElMessageBox.prompt(
    `为客户「${a.username}」设置节点流量配额（GB），输入 0 关闭。当前已用: ${formatBytes(a.traffic_used || 0)}`,
    '设置客户配额', {
      inputValue: a.traffic_limit_bytes ? String(Math.round(a.traffic_limit_bytes / 1073741824)) : '100',
      inputPattern: /^\d+$/,
      inputErrorMessage: '请输入数字（GB）'
    }
  ).catch(() => ({}))
  if (value === undefined) return
  const gb = parseInt(value, 10)
  try {
    await adminAPI.updateUserCustomNodeQuota(node.id, a.id, gb > 0
      ? { enabled: true, limit_bytes: gb * 1073741824 }
      : { enabled: false, limit_bytes: 0 })
    ElMessage.success('客户配额已更新')
    loadAssignments(node)
    loadSelfHostNodes()
  } catch (e) {
    ElMessage.error(apiErrorMessage(e, '设置失败'))
  }
}

// ===== VPS 自动搭建 =====
const showVpsDialog = ref(false)
const deployingVPS = ref(false)
const vpsMode = ref('single')
const vpsReuseNodeId = ref(0) // >0 表示复用该节点记录重装（同一 VPS 二次部署时由后端占用提示触发）
const vpsForm = reactive({
  name: '', protocol: 'vless-ws', protocols: ['vless-ws', 'vless-reality', 'trojan-ws', 'ss'],
  domain: '', email: '', ssh_host: '', ssh_port: 22, ssh_user: 'root', ssh_pass: ''
})
// 已保存的 VPS 档案（后端按 ssh_host 去重聚合，含上次域名/协议/节点数）
const savedVpsList = ref([])
const savedVpsLoading = ref(false)
// tab 切换：自建节点 / 已保存的 VPS（与「用户分析」页同款）
const activeTab = ref('nodes')
// 已保存 VPS：接口一次返回全部，前端分页
const savedVpsPage = reactive({ page: 1, size: 10 })
const savedVpsPaged = computed(() => {
  const start = (savedVpsPage.page - 1) * savedVpsPage.size
  return savedVpsList.value.slice(start, start + savedVpsPage.size)
})
const redeployingVpsKey = ref('')
const selectedSavedVps = ref('') // 弹窗内下拉选中项（保留旧交互）
const savedSelectedHasPassword = ref(false)
const selectedVpsName = computed(() => {
  const v = savedVpsList.value.find(x => x.key === selectedSavedVps.value)
  return v ? v.node_name || v.ssh_host : ''
})
// 已保存 VPS 的 key → node_id（有加密密码的节点，用于免密部署）
const savedVpsNodeIdMap = ref({})
// 删除已保存的 VPS 档案：勾选/全选 + 单删/批量删
const selectedSavedVpsRows = ref([])
const isSavedVpsSelected = (row) => selectedSavedVpsRows.value.some(x => x.key === row.key)
const allSavedVpsSelected = computed(() => savedVpsPaged.value.length > 0 && savedVpsPaged.value.every(r => isSavedVpsSelected(r)))
const toggleSavedVpsRow = (row, v) => {
  if (v) {
    if (!isSavedVpsSelected(row)) selectedSavedVpsRows.value.push(row)
  } else {
    selectedSavedVpsRows.value = selectedSavedVpsRows.value.filter(x => x.key !== row.key)
  }
}
const toggleAllSavedVps = (v) => {
  const page = savedVpsPaged.value
  if (v) {
    for (const r of page) {
      if (!isSavedVpsSelected(r)) selectedSavedVpsRows.value.push(r)
    }
  } else {
    selectedSavedVpsRows.value = selectedSavedVpsRows.value.filter(x => !page.some(r => r.key === x.key))
  }
}
const showDeleteVpsDialog = ref(false)
const deleteVpsTargets = ref([])
const deleteVpsNodes = ref(false)
const deletingVps = ref(false)

// 协议中文展示（VPS 档案列表用）
const protocolDisplayMap = {
  'vless-ws': 'VLESS+WS', 'vmess-ws': 'VMess+WS', 'vless-reality': 'VLESS+Reality',
  'vless-reality-grpc': 'Reality+gRPC', 'vless-reality-xhttp': 'Reality+XHTTP',
  'vless-grpc-tls': 'VLESS+gRPC+TLS', 'vless-tcp-tls': 'VLESS+TCP+TLS+Vision',
  'trojan-tcp-tls': 'Trojan+TCP+TLS',
  'trojan-ws': 'Trojan+WS', 'trojan-grpc-tls': 'Trojan+gRPC+TLS',
  'hysteria2': 'Hysteria2', 'tuic': 'TUIC', 'ss': 'Shadowsocks',
  'anytls': 'AnyTLS', 'vmess-httpupgrade': 'VMess+HTTPUpgrade'
}
const formatVpsProtocols = (v) => {
  const keys = (v.protocol_list && v.protocol_list.length) ? v.protocol_list : (v.protocol ? [v.protocol] : [])
  if (!keys.length) return v.deploy_mode === 'multi' ? '多协议' : '未记录'
  if (keys.length > 3) return `${keys.slice(0, 3).map(k => protocolDisplayMap[k] || k).join('、')} 等 ${keys.length} 个`
  return keys.map(k => protocolDisplayMap[k] || k).join('、')
}

const loadSavedVps = async () => {
  savedVpsLoading.value = true
  try {
    const res = await adminAPI.getSavedSelfHostVPS()
    const list = unwrapList(res)
    savedVpsList.value = list
    // key → node_id 映射（有密码的节点）
    const idMap = {}
    for (const v of list) {
      if (v.node_id) idMap[v.key] = v.node_id
    }
    savedVpsNodeIdMap.value = idMap
    // 列表刷新后剔除已不存在的选中项
    if (selectedSavedVpsRows.value.length) {
      selectedSavedVpsRows.value = selectedSavedVpsRows.value.filter(sel => list.some(r => r.key === sel.key))
    }
  } catch (e) {
    console.warn('加载已保存 VPS 失败', e)
  } finally {
    savedVpsLoading.value = false
  }
}

// 跳到「自建节点」tab 并按该 VPS 地址搜索
const jumpToVpsNodes = (v) => {
  activeTab.value = 'nodes'
  selfHostSearch.value = v.ssh_host || ''
  selfHostPagination.page = 1
  loadSelfHostNodes()
}

// 打开「删除已保存的 VPS」确认框（单台）
const openDeleteSavedVps = (v) => {
  deleteVpsTargets.value = [v]
  deleteVpsNodes.value = false
  showDeleteVpsDialog.value = true
}

// 打开「删除已保存的 VPS」确认框（批量：工具栏「删除所选」）
const openBatchDeleteSavedVps = () => {
  if (!selectedSavedVpsRows.value.length) return ElMessage.warning('请先选择要删除的 VPS')
  deleteVpsTargets.value = [...selectedSavedVpsRows.value]
  deleteVpsNodes.value = false
  showDeleteVpsDialog.value = true
}

// 确认删除：默认仅移除保存的 SSH 档案（保留节点）；勾选后连同这些 VPS 上的自建节点一起删除
const confirmDeleteSavedVps = async () => {
  const targets = deleteVpsTargets.value
  if (!targets.length) return
  deletingVps.value = true
  try {
    let res
    if (targets.length === 1) {
      const v = targets[0]
      res = await adminAPI.deleteSavedSelfHostVPS({
        ssh_host: v.ssh_host,
        ssh_port: v.ssh_port || 22,
        delete_nodes: deleteVpsNodes.value ? 'true' : 'false'
      })
    } else {
      res = await adminAPI.batchDeleteSavedSelfHostVPS({
        vps: targets.map(v => ({ ssh_host: v.ssh_host, ssh_port: v.ssh_port || 22 })),
        delete_nodes: !!deleteVpsNodes.value
      })
    }
    if (res.data?.success) {
      ElMessage.success(res.data.message || '已删除')
      showDeleteVpsDialog.value = false
      deleteVpsTargets.value = []
      selectedSavedVpsRows.value = []
      if (deleteVpsNodes.value) loadSelfHostNodes()
      await loadSavedVps()
      const maxPage = Math.max(1, Math.ceil(savedVpsList.value.length / savedVpsPage.size))
      if (savedVpsPage.page > maxPage) savedVpsPage.page = maxPage
    } else {
      ElMessage.error(res.data?.message || '删除失败')
    }
  } catch (e) {
    ElMessage.error(apiErrorMessage(e, '删除失败'))
  } finally {
    deletingVps.value = false
  }
}

// 切到「已保存的 VPS」tab 时按需加载（首次进入才请求，避免每次进页面都多打一次接口）
watch(activeTab, (v) => {
  if (v === 'vps' && !savedVpsList.value.length) loadSavedVps()
})

// 弹窗内下拉应用（保留：从弹窗顶部下拉选择自动填充）
const applySavedVps = (key) => {
  if (!key) {
    savedSelectedHasPassword.value = false
    return
  }
  const v = savedVpsList.value.find(x => x.key === key)
  if (!v) return
  vpsForm.ssh_host = v.ssh_host
  vpsForm.ssh_port = v.ssh_port
  vpsForm.ssh_user = v.ssh_user
  vpsForm.ssh_pass = '' // 密码留空，后端用已保存的加密密码
  savedSelectedHasPassword.value = v.has_password
  // 若该 VPS 已有节点，直接标记复用（二次搭建=重装，避免幽灵节点）
  const nodeId = savedVpsNodeIdMap.value[key]
  if (nodeId) vpsReuseNodeId.value = nodeId
}

// 一键重新搭建：直接用该 VPS 上次的信息（域名/协议/密码）部署
const redeploySavedVps = async (v) => {
  // 该 VPS 没有已保存的 SSH 密码 → 不能一键，引导打开编辑弹窗输入密码
  if (!v.has_password) {
    ElMessage.warning('该 VPS 没有已保存的 SSH 密码，请在弹出的窗口中输入密码后搭建')
    editSavedVps(v)
    return
  }
  const protoDesc = formatVpsProtocols(v)
  const confirmMsg = `将使用该 VPS 上次的配置重新搭建：\n\n` +
    `VPS：${v.ssh_host}:${v.ssh_port || 22}\n` +
    `上次节点：${v.node_name || '-'}\n` +
    `域名：${v.domain || '（无）'}\n` +
    `协议：${protoDesc}\n` +
    `密码：使用已保存的凭据\n` +
    `\n继续将覆盖该 VPS 上现有节点并使其失效。是否继续？`
  try {
    await ElMessageBox.confirm(confirmMsg, '一键重新搭建', {
      confirmButtonText: '开始搭建', cancelButtonText: '取消', type: 'warning', confirmButtonClass: 'danger-confirm'
    })
  } catch (e) {
    return // 用户取消
  }
  redeployingVpsKey.value = v.key
  try {
    const payload = {
      name: v.node_name || v.ssh_host,
      ssh_host: v.ssh_host,
      ssh_port: v.ssh_port || 22,
      ssh_user: v.ssh_user || 'root',
      ssh_pass: '',
      saved_ssh_id: v.node_id || 0,
      reuse_node_id: v.main_node_id || v.node_id || 0,
    }
    if (v.deploy_mode === 'multi' || (v.protocol_list && v.protocol_list.length > 1)) {
      // 多协议：恢复协议列表 + 域名
      payload.domain = v.domain || ''
      payload.email = ''
      payload.protocols = (v.protocol_list && v.protocol_list.length) ? v.protocol_list : ['vless-ws', 'vless-reality', 'trojan-ws', 'ss']
      const res = await adminAPI.deploySelfHostVPSDomain(payload)
      if (res.data?.success) {
        ElMessage.success(res.data.message || '重新搭建完成')
        loadSelfHostNodes()
        loadSavedVps()
      } else {
        ElMessage.error(res.data?.message || '重新搭建失败')
      }
    } else {
      payload.protocol = v.protocol || 'vless-ws'
      const res = await adminAPI.deploySelfHostVPS(payload)
      if (res.data?.success) {
        ElMessage.success(res.data.message || '重新搭建完成')
        loadSelfHostNodes()
        loadSavedVps()
      } else {
        ElMessage.error(res.data?.message || '重新搭建失败')
      }
    }
  } catch (e) {
    const resp = e.response?.data
    // 密码未保存时需要手动输入：打开搭建弹窗并回填信息
    if (resp?.reason === 'vps_occupied' || (resp && !resp.success)) {
      // 后端拒绝（可能占用/无密码）→ 回退到编辑模式
      editSavedVps(v)
      ElMessage.warning('已回退到编辑模式，请补充信息后重试: ' + (resp?.message || e.message))
    } else {
      ElMessage.error('重新搭建失败: ' + (resp?.message || e.message))
    }
  } finally {
    redeployingVpsKey.value = ''
  }
}

// 编辑搭建：把该 VPS 档案回填到搭建弹窗（可修改后再搭建）
const editSavedVps = (v) => {
  vpsMode.value = (v.deploy_mode === 'multi' || (v.protocol_list && v.protocol_list.length > 1)) ? 'domain' : 'single'
  Object.assign(vpsForm, {
    name: v.node_name || '',
    domain: v.domain || '',
    email: '',
    protocols: (v.protocol_list && v.protocol_list.length) ? v.protocol_list : ['vless-ws', 'vless-reality', 'trojan-ws', 'ss'],
    protocol: v.protocol || 'vless-ws',
    ssh_host: v.ssh_host,
    ssh_port: v.ssh_port || 22,
    ssh_user: v.ssh_user || 'root',
    ssh_pass: ''
  })
  selectedSavedVps.value = v.key
  savedSelectedHasPassword.value = v.has_password
  vpsReuseNodeId.value = v.main_node_id || v.node_id || 0
  showVpsDialog.value = true
}

const openVpsDialog = () => {
  Object.assign(vpsForm, { name: '', domain: '', email: '', ssh_host: '', ssh_pass: '' })
  vpsReuseNodeId.value = 0
  selectedSavedVps.value = ''
  savedSelectedHasPassword.value = false
  showVpsDialog.value = true
  loadSavedVps()
}
const deploySelfHostVPSNode = async () => {
  deployingVPS.value = true
  try {
    const payload = { name: vpsForm.name, ssh_host: vpsForm.ssh_host, ssh_port: vpsForm.ssh_port, ssh_user: vpsForm.ssh_user, ssh_pass: vpsForm.ssh_pass }
    // 使用已保存 VPS 的加密密码（未手动输入密码时）：传 saved_ssh_id，后端解密连接
    if (!payload.ssh_pass && selectedSavedVps.value) {
      const nodeId = savedVpsNodeIdMap.value[selectedSavedVps.value]
      if (nodeId) {
        payload.saved_ssh_id = nodeId
        payload.ssh_pass = ''
      }
    }
    // 复用模式：携带 reuse_node_id，后端复用原节点记录重装（不新建，避免幽灵节点）
    if (vpsReuseNodeId.value) payload.reuse_node_id = vpsReuseNodeId.value
    if (vpsMode.value === 'domain') {
      payload.domain = vpsForm.domain
      payload.email = vpsForm.email
      payload.protocols = vpsForm.protocols
    } else {
      payload.protocol = vpsForm.protocol
    }
    const res = vpsMode.value === 'domain'
      ? await adminAPI.deploySelfHostVPSDomain(payload)
      : await adminAPI.deploySelfHostVPS(payload)
    if (res.data?.success) {
      ElMessage.success(res.data.message || 'VPS 自动搭建完成')
      showVpsDialog.value = false
      vpsReuseNodeId.value = 0
      selectedSavedVps.value = ''
      loadSelfHostNodes()
    } else {
      ElMessage.error(res.data?.message || '搭建失败')
    }
  } catch (e) {
    const resp = e.response?.data
    // 该 VPS 已部署过节点：提示并让管理员确认复用（覆盖旧节点重装）
    if (resp?.reason === 'vps_occupied' && resp?.data?.existing_node_id) {
      const exId = resp.data.existing_node_id
      const exName = resp.data.existing_node_name || '旧节点'
      try {
        await ElMessageBox.confirm(
          `该 VPS 已部署自建节点「${exName}」（#${exId}）。\n\n继续将覆盖它的配置并使其失效（旧节点会消失）。\n是否复用该节点重新搭建？`,
          '检测到同一 VPS 已有节点',
          { confirmButtonText: '复用并重新搭建', cancelButtonText: '取消', type: 'warning', confirmButtonClass: 'danger-confirm' }
        )
        vpsReuseNodeId.value = exId
        await deploySelfHostVPSNode()
        return
      } catch (confirmErr) {
        // 用户取消
      }
    } else {
      ElMessage.error('搭建失败: ' + (resp?.message || e.message))
    }
  } finally {
    deployingVPS.value = false
  }
}

// ===== 手动搭建 =====
const showManualDialog = ref(false)
const creatingManual = ref(false)
const manualNode = ref(null)
const manualForm = reactive({ name: '', protocol: 'vless-ws' })
const openManualDialog = () => {
  manualNode.value = null
  showManualDialog.value = true
}
const createManualNode = async () => {
  creatingManual.value = true
  try {
    const res = await adminAPI.createSelfHostNode({ name: manualForm.name, protocol: manualForm.protocol })
    if (res.data?.success) {
      manualNode.value = res.data.data
      loadSelfHostNodes()
    } else {
      ElMessage.error(res.data?.message || '创建失败')
    }
  } catch (e) {
    ElMessage.error(apiErrorMessage(e, '创建失败'))
  } finally {
    creatingManual.value = false
  }
}
const copyManualCmd = () => {
  if (manualNode.value?.install_cmd) {
    copyToClipboard(manualNode.value.install_cmd, '安装命令已复制')
  }
}

// ===== 批量管理 =====
const managingSelfHostId = ref(null)
const selfHostManage = async (node, action, extra = {}) => {
  managingSelfHostId.value = node.id
  try {
    let res
    if (action === 'traffic-limit') {
      res = await adminAPI.selfHostTrafficLimit(node.id, extra)
    } else {
      res = await adminAPI.selfHostManage(node.id, action, extra)
    }
    if (res.data?.success) {
      ElMessage.success(res.data.message || '操作成功')
      loadSelfHostNodes()
    } else {
      ElMessage.error(res.data?.message || '操作失败')
    }
  } catch (e) {
    ElMessage.error(apiErrorMessage(e, '操作失败'))
  } finally {
    managingSelfHostId.value = null
  }
}
const onSelfHostManage = async (node, action) => {
  if (action === 'status') {
    const res = await adminAPI.selfHostManage(node.id, 'status').catch(() => null)
    if (res?.data?.success) {
      ElMessageBox.alert(`<pre style="white-space:pre-wrap;font-size:12px">${res.data.data?.status || '无输出'}</pre>`, `节点「${node.name}」远程状态`, { dangerouslyUseHTMLString: true })
    }
  } else if (action === 'reset') {
    const ok = await confirmAction(`确认重置节点「${node.name}」的凭据（重新生成 UUID）？`)
    if (!ok) return
    await selfHostManage(node, 'reset')
  } else if (action === 'change-password') {
    const { value } = await ElMessageBox.prompt('输入新的 UUID（密码）', '更改节点密码', {
      inputPattern: /^[0-9a-fA-F-]{36}$/,
      inputErrorMessage: '请输入合法的 UUID（36位，含横线）'
    }).catch(() => ({}))
    if (!value) return
    await selfHostManage(node, 'change-password', { new_pass: value })
  } else if (action === 'change-port') {
    // 多协议节点：自动随机分配互不重复端口（后端处理）；单协议节点：输入新端口
    if (node.deploy_mode === 'multi') {
      const ok = await confirmAction(`节点「${node.name}」是多协议节点，确认为其所有协议随机分配新的互不重复端口？`)
      if (!ok) return
      await selfHostManage(node, 'change-port', { new_port: 0 })
    } else {
      const { value } = await ElMessageBox.prompt('输入新的监听端口', '更改端口', {
        inputPattern: /^\d+$/,
        inputErrorMessage: '端口需在 1-65535'
      }).catch(() => ({}))
      if (!value) return
      const port = parseInt(value, 10)
      if (port < 1 || port > 65535) return ElMessage.warning('端口需在 1-65535')
      await selfHostManage(node, 'change-port', { new_port: port })
    }
  } else if (action === 'reinstall') {
    const ok = await confirmAction(`确认在 VPS「${node.ssh_host || node.name}」上重新搭建节点？会重新安装 sing-box。`)
    if (!ok) return
    await selfHostManage(node, 'reinstall')
  } else if (action === 'traffic-limit') {
    const { value } = await ElMessageBox.prompt(
      `输入流量配额（GB），输入 0 或取消关闭配额。当前已用: ${formatBytes(node.traffic_up + node.traffic_down)}`,
      '设置流量配额', {
        inputValue: node.traffic_limit_bytes ? String(Math.round(node.traffic_limit_bytes / 1073741824)) : '100',
        inputPattern: /^\d+$/,
        inputErrorMessage: '请输入数字（GB）'
      }
    ).catch(() => ({}))
    if (value === undefined) return
    const gb = parseInt(value, 10)
    if (gb > 0) {
      await selfHostManage(node, 'traffic-limit', { enabled: true, limit_bytes: gb * 1073741824 })
    } else {
      await selfHostManage(node, 'traffic-limit', { enabled: false, limit_bytes: 0 })
    }
  } else if (action === 'update-ssh') {
    const { value } = await ElMessageBox.prompt(
      '输入新的 VPS root 密码（或首次为手动节点配置 SSH 凭据）', '更新SSH凭据', {
        inputType: 'password',
        inputErrorMessage: '密码不能为空'
      }
    ).catch(() => ({}))
    if (!value) return
    managingSelfHostId.value = node.id
    try {
      await adminAPI.selfHostUpdateSSH(node.id, { ssh_pass: value, ssh_host: node.ssh_host || '', ssh_port: node.ssh_port || 22, ssh_user: node.ssh_user || 'root' })
      ElMessage.success('SSH 凭据已更新')
      loadSelfHostNodes()
    } catch (e) {
      ElMessage.error(apiErrorMessage(e, '更新失败'))
    } finally {
      managingSelfHostId.value = null
    }
  } else if (action === 'reset-traffic') {
    const ok = await confirmAction(`确认清零节点「${node.name}」的已用流量？`)
    if (!ok) return
    managingSelfHostId.value = node.id
    try {
      await adminAPI.selfHostResetTraffic(node.id)
      ElMessage.success('流量已清零')
      loadSelfHostNodes()
    } catch (e) {
      ElMessage.error(apiErrorMessage(e, '清零失败'))
    } finally {
      managingSelfHostId.value = null
    }
  }
}
const trafficPercent = (n) => {
  if (!n.traffic_limit_bytes) return 0
  const used = (n.traffic_up || 0) + (n.traffic_down || 0)
  return Math.min(100, Math.round((used / n.traffic_limit_bytes) * 100))
}
const trafficColor = (n) => {
  const p = trafficPercent(n)
  if (p >= 90) return '#f56c6c'
  if (p >= 60) return '#e6a23c'
  return '#67c23a'
}

onMounted(() => {
  loadSelfHostNodes()
  loadSavedVps() // 页面加载即展示已保存的 VPS 档案
})
</script>

<style scoped>
.mobile-table-hint {
  margin: 6px 0 8px;
  padding: 6px 10px;
  border-radius: 6px;
  background: var(--el-fill-color-light, #f5f7fa);
  color: var(--el-text-color-secondary, #909399);
  font-size: 12px;
  text-align: center;
}

/* 已保存 VPS 弹窗：顶部提示条 + 桌面表格 / 移动卡片 */
.saved-vps-dialog-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}
.saved-vps-dialog-tip {
  font-size: 12px;
  color: #909399;
  line-height: 1.5;
}
.selfhost-tabs .vps-address {
  font-weight: 600;
  color: #303133;
}
.selfhost-tabs .sub-text {
  color: #909399;
  font-weight: 400;
}
/* tab 标题上的数量徽标 */
.tab-count {
  margin-left: 4px;
}
.saved-vps-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
  flex-wrap: wrap;
}
.saved-vps-mobile-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-height: 58vh;
  overflow-y: auto;
}
.saved-vps-toolbar-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.delete-vps-targets {
  max-height: 180px;
  overflow-y: auto;
  border: 1px solid var(--el-border-color-lighter, #ebeef5);
  border-radius: 6px;
  padding: 8px 12px;
}
.delete-vps-target-row {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  padding: 4px 0;
  font-size: 13px;
}
.saved-vps-mobile-card {
  border: 1px solid #ebeef5;
  border-radius: 10px;
  padding: 10px 12px;
  background: #fff;
}
.saved-vps-mobile-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 6px;
}
.saved-vps-mobile-meta {
  display: flex;
  flex-direction: column;
  gap: 3px;
  font-size: 12px;
  color: #606266;
  margin-bottom: 8px;
  word-break: break-all;
}
.saved-vps-mobile-actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

/* 与其它管理列表一致的筛选条（搜索 + 查询 + 重置） */
.list-filter-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 10px;
  flex-wrap: wrap;
}
.list-search-input {
  flex: 1 1 260px;
  max-width: 420px;
}

/* 表格内紧凑展示 */
.selfhost-table .node-name-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.selfhost-table .node-name-text {
  font-weight: 600;
  color: #303133;
}
.selfhost-table .node-name-tags {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
}
.selfhost-table .traffic-inline {
  font-variant-numeric: tabular-nums;
  color: #606266;
  font-size: 12px;
}
.selfhost-table .sub-text {
  color: #909399;
}

/* 展开行：流量配额 / 分配客户 / SSH 信息 */
.selfhost-expand {
  padding: 4px 12px 10px;
}
.expand-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 6px 16px;
  margin-bottom: 8px;
}
.expand-item {
  display: flex;
  gap: 8px;
  font-size: 12px;
}
.expand-item .detail-label {
  color: #909399;
  flex: 0 0 64px;
}
.expand-item .detail-value {
  color: #303133;
  word-break: break-all;
}

.admin-selfhost-nodes {
  padding: 12px;
}
@media (max-width: 768px) {
  .admin-selfhost-nodes {
    padding: 10px;
  }
}
.list-card {
  border-radius: 8px;
  border: 1px solid var(--el-border-color-lighter);
}
.selfhost-guide {
  margin-bottom: 14px;
}
/* 批量操作工具栏 */
.batch-toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 12px;
  margin-bottom: 12px;
  background: var(--el-fill-color-light);
  border-radius: 8px;
  flex-wrap: wrap;
}
.node-checkbox {
  margin-right: 2px;
}
.selfhost-node-card {
  border: 1px solid var(--el-border-color-lighter);
  border-radius: 8px;
  padding: 12px 14px;
  margin-bottom: 12px;
  background: var(--el-bg-color);
}
.selfhost-node-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 10px;
}
.selfhost-node-title {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}
.selfhost-node-name {
  font-weight: 600;
  font-size: 15px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.selfhost-node-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px 12px;
}
.selfhost-node-item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.detail-label {
  font-size: 12px;
  color: var(--el-text-color-secondary);
}
.detail-value {
  font-size: 13px;
  font-weight: 600;
  color: var(--el-text-color-primary);
  word-break: break-all;
}
.vps-form {
  margin-top: 4px;
}
.inline-fields-row {
  display: flex;
  gap: 12px;
}
.inline-fields-row .flex-1 {
  flex: 1;
}
.input-full {
  width: 100%;
}
.full-width-control {
  width: 100%;
}
.subscription-tip {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin-top: 8px;
  padding: 8px 10px;
  background: var(--el-fill-color-light);
  border-radius: 6px;
  font-size: 12px;
  color: var(--el-text-color-secondary);
  line-height: 1.6;
}
.mb-3 {
  margin-bottom: 12px;
}
.vps-mode-switch {
  margin-bottom: 4px;
}
.form-tip {
  font-size: 12px;
  color: var(--el-text-color-secondary);
  margin-top: 4px;
}
.saved-vps-section {
  background: var(--el-fill-color-light);
  border: 1px solid var(--el-border-color-lighter);
  border-radius: 8px;
  padding: 10px 12px;
}
.saved-vps-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}
.saved-vps-label {
  font-size: 13px;
  font-weight: 600;
  color: var(--el-text-color-primary);
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.vps-address {
  font-weight: 600;
  font-size: 14px;
  color: var(--el-text-color-primary);
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
}
.traffic-limit-bar {
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px dashed var(--el-border-color-lighter);
}
.traffic-limit-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 6px;
}
.traffic-limit-tip {
  font-size: 12px;
  color: var(--el-text-color-placeholder);
  margin-top: 4px;
}
.assignments-section {
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px dashed var(--el-border-color-lighter);
}
.assignments-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 6px;
}
.assignment-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 6px 0;
}
.assignment-user {
  display: flex;
  flex-direction: column;
  min-width: 0;
  width: 160px;
}
.assignment-name {
  font-weight: 600;
  font-size: 13px;
}
.assignment-email {
  font-size: 11px;
  color: var(--el-text-color-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.assignment-quota {
  flex: 1;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.assignment-progress {
  flex: 1;
  min-width: 60px;
}
.assignment-quota-text {
  font-size: 12px;
  color: var(--el-text-color-secondary);
  white-space: nowrap;
}
.assignment-noquota {
  font-size: 12px;
  color: var(--el-text-color-placeholder);
}
.selfhost-cmd-box {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  background: #1e1e1e;
  border-radius: 6px;
  padding: 10px 12px;
  margin-bottom: 12px;
}
.selfhost-cmd-text {
  flex: 1;
  min-width: 0;
  font-family: monospace;
  font-size: 12px;
  color: #d4d4d4;
  word-break: break-all;
  line-height: 1.6;
  user-select: all;
}
.selfhost-copy-btn {
  flex-shrink: 0;
}
.danger-menu-item {
  color: var(--el-color-danger);
}
@media (max-width: 768px) {
  .selfhost-node-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .inline-fields-row {
    flex-direction: column;
    gap: 0;
  }
}
</style>
