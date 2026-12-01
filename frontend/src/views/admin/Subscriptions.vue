<template>
  <div class="list-container admin-subscriptions">
    <el-card class="list-card">
      <template #header>
        <div class="card-header">
          <span>订阅列表</span>
          <div class="header-actions desktop-only">
            <el-button type="success" @click="exportSubscriptions">
              <el-icon><Download /></el-icon>
              导出订阅
            </el-button>
            <el-button type="warning" @click="clearAllDevices">
              <el-icon><Delete /></el-icon>
              清理设备数
            </el-button>
            <el-button type="info" @click="showColumnSettings = true">
              <el-icon><Setting /></el-icon>
              列设置
            </el-button>
            <el-button type="primary" @click="sortByApple">
              <el-icon><Apple /></el-icon>
              通用订阅
            </el-button>
            <el-button type="success" @click="sortByOnline">
              <el-icon><Monitor /></el-icon>
              在线
            </el-button>
            <el-button type="default" @click="sortByCreatedTime">
              最新↓<el-icon class="el-icon--right"><arrow-down /></el-icon>
            </el-button>
            <el-dropdown @command="handleSortCommand">
              <el-button type="default">
                更多排序<el-icon class="el-icon--right"><arrow-down /></el-icon>
              </el-button>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item command="add_time_desc">添加时间 (降序)</el-dropdown-item>
                  <el-dropdown-item command="add_time_asc">添加时间 (升序)</el-dropdown-item>
                  <el-dropdown-item command="expire_time_desc">到期时间 (降序)</el-dropdown-item>
                  <el-dropdown-item command="expire_time_asc">到期时间 (升序)</el-dropdown-item>
                  <el-dropdown-item command="device_count_desc">设备数量 (降序)</el-dropdown-item>
                  <el-dropdown-item command="device_count_asc">设备数量 (升序)</el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
          </div>
        </div>
      </template>
      <div class="mobile-action-bar">
        <div class="mobile-search-section">
          <div class="search-input-wrapper">
            <el-input
              v-model="searchForm.keyword"
              placeholder="搜索 QQ / 邮箱 / 订阅ID / 客户ID"
              class="mobile-search-input"
              clearable
              @input="debouncedSearchSubscriptions"
              @clear="searchSubscriptions"
              @keyup.enter="searchSubscriptions"
            />
            <el-button 
              @click="searchSubscriptions" 
              class="search-button-inside"
              type="default"
              plain
            >
              <el-icon><Search /></el-icon>
            </el-button>
          </div>
        </div>
        <div class="mobile-quick-actions">
          <div class="mobile-toolbar-grid mobile-toolbar-grid--five">
            <el-button 
              class="mobile-toolbar-item"
              size="small" 
              :type="currentSort === 'add_time_desc' ? 'primary' : 'default'"
              @click="sortByCreatedTime"
              plain
            >
              <el-icon><Clock /></el-icon>
              最新
            </el-button>
            <el-button 
              class="mobile-toolbar-item"
              size="small" 
              :type="currentSort.includes('apple') ? 'primary' : 'default'"
              @click="sortByApple"
              plain
            >
              <el-icon><Apple /></el-icon>
              通用订阅
            </el-button>
            <el-button 
              class="mobile-toolbar-item"
              size="small" 
              :type="currentSort.includes('online') ? 'primary' : 'default'"
              @click="sortByOnline"
              plain
            >
              <el-icon><Monitor /></el-icon>
              在线
            </el-button>
            <el-dropdown class="mobile-toolbar-dropdown" @command="handleSortCommand" trigger="click">
              <el-button class="mobile-toolbar-item" size="small" type="default" plain>
                <el-icon><Sort /></el-icon>
                更多
              </el-button>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item command="add_time_desc">添加时间 (降序)</el-dropdown-item>
                  <el-dropdown-item command="add_time_asc">添加时间 (升序)</el-dropdown-item>
                  <el-dropdown-item command="expire_time_desc">到期时间 (降序)</el-dropdown-item>
                  <el-dropdown-item command="expire_time_asc">到期时间 (升序)</el-dropdown-item>
                  <el-dropdown-item command="device_count_desc">设备数量 (降序)</el-dropdown-item>
                  <el-dropdown-item command="device_count_asc">设备数量 (升序)</el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
            <el-dropdown class="mobile-toolbar-dropdown" @command="handleLineTypeFilter" trigger="click">
              <el-button class="mobile-toolbar-item" size="small" :type="searchForm.line_type ? 'primary' : 'default'" plain>
                <el-icon><Connection /></el-icon>
                {{ getLineTypeFilterText() }}
              </el-button>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item command="">全部线路</el-dropdown-item>
                  <el-dropdown-item command="special_only">仅专线</el-dropdown-item>
                  <el-dropdown-item command="special_with_normal">专线+普通线路</el-dropdown-item>
                  <el-dropdown-item command="normal">普通线路</el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
            <el-dropdown class="mobile-toolbar-dropdown mobile-toolbar-dropdown--wide" @command="handleActionCommand" trigger="click" placement="bottom-end">
              <el-button class="mobile-toolbar-item" type="primary" size="small" plain>
                <el-icon><Operation /></el-icon>
                更多操作
              </el-button>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item command="export">
                    <el-icon><Download /></el-icon>
                    导出订阅
                  </el-dropdown-item>
                  <el-dropdown-item command="clearDevices">
                    <el-icon><Delete /></el-icon>
                    清理设备数
                  </el-dropdown-item>
                  <el-dropdown-item command="columnSettings">
                    <el-icon><Setting /></el-icon>
                    列设置
                  </el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
          </div>
        </div>
      </div>
      <!-- 精确用户过滤（从仪表盘实时动态/用户列表点进来时带上的 user_id）：
           显示为可关闭的标签，避免与搜索框语义混淆 -->
      <div v-if="userFilter" class="user-filter-bar">
        <el-tag type="primary" effect="light" closable @close="clearUserFilter">
          仅显示用户：{{ userFilter.label || ('ID ' + userFilter.id) }}
        </el-tag>
      </div>
      <el-form :inline="true" :model="searchForm" class="search-form list-filter-form desktop-only">
        <el-form-item label="搜索">
          <el-input
            v-model="searchForm.keyword"
            placeholder="输入QQ、订阅地址、订阅ID 或 客户ID 进行搜索"
            class="subscription-search-input"
            clearable
            @input="debouncedSearchSubscriptions"
            @clear="searchSubscriptions"
            @keyup.enter="searchSubscriptions"
          />
        </el-form-item>
        <el-form-item label="状态">
          <el-select v-model="searchForm.status" placeholder="选择状态" clearable class="subscription-status-select" @change="searchSubscriptions">
            <el-option label="全部" value="" />
            <el-option label="活跃" value="active" />
            <el-option label="已过期" value="expired" />
          </el-select>
        </el-form-item>
        <el-form-item label="线路">
          <el-select v-model="searchForm.line_type" placeholder="选择线路类型" clearable class="subscription-status-select" @change="searchSubscriptions">
            <el-option label="全部" value="" />
            <el-option label="仅专线" value="special_only" />
            <el-option label="专线+普通线路" value="special_with_normal" />
            <el-option label="普通线路" value="normal" />
          </el-select>
        </el-form-item>
        <el-form-item>
          <el-button type="primary" @click="searchSubscriptions">
            <el-icon><Search /></el-icon>
            搜索
          </el-button>
          <el-button @click="resetSearch">
            <el-icon><Refresh /></el-icon>
            重置
          </el-button>
        </el-form-item>
      </el-form>
      <div class="batch-actions" v-if="selectedSubscriptions.length > 0">
        <div class="batch-info">
          <span>已选择 {{ selectedSubscriptions.length }} 个订阅</span>
        </div>
        <div class="batch-buttons">
          <el-button type="success" @click="batchEnableSubscriptions" :loading="batchOperating">
            <el-icon><Check /></el-icon>
            批量启用
          </el-button>
          <el-button type="warning" @click="batchDisableSubscriptions" :loading="batchOperating">
            <el-icon><Close /></el-icon>
            批量禁用
          </el-button>
          <el-button type="primary" @click="batchResetSubscriptions" :loading="batchOperating">
            <el-icon><Refresh /></el-icon>
            批量重置
          </el-button>
          <el-button type="info" @click="batchSendAdminSubEmail" :loading="batchOperating">
            <el-icon><Message /></el-icon>
            发送订阅邮件
          </el-button>
          <el-button type="danger" @click="batchDeleteSubscriptions" :loading="batchOperating">
            <el-icon><Delete /></el-icon>
            批量删除
          </el-button>
          <el-button @click="clearSelection">
            <el-icon><Close /></el-icon>
            取消选择
          </el-button>
        </div>
      </div>
      <ResponsiveDataView
        class="subscriptions-data-view"
        :data="subscriptions"
        :fields="mobileSubscriptionFields"
        :loading="loading"
        title-field=""
        empty-title="暂无订阅记录"
        empty-description="可调整筛选条件后重试"
        selectable
        :selected-rows="selectedSubscriptions"
        @selection-change="handleSelectionChange"
      >
        <!-- 卡片头部（勾选框右侧）：显示用户名。
             此前没传 #header，MobileCardList 用 title-field="" 渲染，卡片上全是 "-"。 -->
        <template #header="{ item }">
          <div class="card-title sub-card-title" :title="subUserName(item)">
            {{ subUserName(item) }}
          </div>
        </template>
        <!-- 手机端备注：与桌面同样自动保存（输入防抖 1 秒 + 失焦立即保存） -->
        <template #field-notes="{ item }">
          <div class="notes-input-wrapper-mobile">
            <el-input
              v-model="item.user_notes"
              type="textarea"
              :rows="2"
              :maxlength="500"
              show-word-limit
              placeholder="点击输入备注，自动保存"
              class="notes-input-mobile"
              @blur="saveSubNotes(item)"
              @input="debounceSaveSubNotes(item)"
            />
            <div v-if="item.savingNotes" class="saving-indicator-mobile">
              <el-icon class="is-loading"><Loading /></el-icon>
              <span>保存中...</span>
            </div>
            <div v-else-if="item.notesSaved" class="saved-indicator-mobile">
              <el-icon><CircleCheckFilled /></el-icon>
              <span>已保存</span>
            </div>
          </div>
        </template>
        <template #table>
          <div class="table-wrapper">
            <el-table 
              ref="tableRef"
              :data="subscriptions" 
              class="admin-subscriptions-table"
              v-loading="loading"
              @selection-change="handleSelectionChange"
              @sort-change="handleSortChange"
              row-key="id"
              stripe
              border
            >
            <el-table-column type="selection" width="55" />
            <el-table-column
              v-if="visibleColumns.includes('qq')"
              label="用户"
              width="150"
              fixed="left"
            >
              <template #default="scope">
                <div class="qq-info">
                  <div class="qq-email">
                    <span>{{ scope.row.user?.email || '未知' }}</span>
                    <el-dropdown
                      trigger="click"
                      @command="mode => updateUserLineMode(scope.row.user, mode)"
                      :disabled="!scope.row.user?.id || scope.row.user?.deleted || lineModeSaving[scope.row.user?.id]"
                    >
                      <el-tag :type="getLineTypeTagType(scope.row.user)" size="small" effect="plain" class="special-user-tag line-mode-tag">
                        {{ getLineTypeTagText(scope.row.user) }}
                      </el-tag>
                      <template #dropdown>
                        <el-dropdown-menu>
                          <el-dropdown-item command="normal">普通线路</el-dropdown-item>
                          <el-dropdown-item command="both" :disabled="!hasAssignedCustomNodes(scope.row.user)">专线+普通线路</el-dropdown-item>
                          <el-dropdown-item command="special_only" :disabled="!hasAssignedCustomNodes(scope.row.user)">仅专线</el-dropdown-item>
                        </el-dropdown-menu>
                      </template>
                    </el-dropdown>
                  </div>
                  <div class="qq-username">{{ scope.row.user?.username || '-' }}</div>
                  <div v-if="scope.row.match_type" class="qq-match-type">
                    <el-tag
                      size="small"
                      :type="scope.row.match_type === 'subscription_id' || scope.row.match_type === 'both' ? 'warning' : scope.row.match_type === 'user_id' ? 'success' : 'info'"
                    >
                      {{ scope.row.match_type === 'subscription_id' ? '订阅ID匹配' : scope.row.match_type === 'both' ? '订阅ID+客户ID' : scope.row.match_type === 'user_id' ? '客户ID匹配' : '关键词匹配' }}
                    </el-tag>
                  </div>
                  <el-button
                    size="small"
                    type="success"
                    @click="showUserDetails(scope.row)"
                    class="detail-btn"
                  >
                    详情
                  </el-button>
                </div>
              </template>
            </el-table-column>
            <el-table-column 
              v-if="visibleColumns.includes('expire_time')" 
              label="结束时间" 
              width="160"
              prop="expire_time"
              sortable="custom"
              :sort-orders="['descending', 'ascending', null]"
            >
              <template #default="scope">
                <div 
                  class="expire-time-section"
                  :class="{ 'expire-time-expired': isExpired(scope.row) }"
                >
                  <el-date-picker
                    v-model="scope.row.expire_time"
                    type="date"
                    placeholder="年/月/日"
                    format="YYYY/MM/DD"
                    value-format="YYYY-MM-DD"
                    size="small"
                    @change="updateExpireTime(scope.row)"
                    class="expire-picker"
                  />
                  <div class="quick-buttons">
                    <el-button size="small" @click="addTime(scope.row, 180)">+半年</el-button>
                    <el-button size="small" @click="addTime(scope.row, 365)">+一年</el-button>
                    <el-button size="small" @click="addTime(scope.row, 730)">+两年</el-button>
                  </div>
                </div>
              </template>
            </el-table-column>
            <el-table-column
              v-if="visibleColumns.includes('qr_code')"
              label="二维码"
              width="96"
              align="center"
            >
              <template #default="scope">
                <div class="qr-code-section">
                  <!-- 表格里不再直接渲染二维码图片（会把行撑高、需要为每行加载外部图片）；
                       改成点击才弹出，弹窗内再生成 -->
                  <el-button
                    v-if="scope.row.subscription_url || scope.row.universal_url"
                    size="small"
                    text
                    type="primary"
                    class="qr-view-btn"
                    @click="showQRCode(scope.row)"
                  >
                    <el-icon><View /></el-icon>二维码
                  </el-button>
                  <el-text v-else type="info" size="small">无订阅</el-text>
                </div>
              </template>
            </el-table-column>
            <el-table-column
              v-if="visibleColumns.includes('sub_urls')"
              label="订阅链接"
              width="132"
              align="center"
            >
              <template #default="scope">
                <!-- 长链接直接铺在表格里会把列撑爆、页面显得错乱；这里只留「点击复制」按钮，
                     链接内容通过 tooltip 与复制结果呈现 -->
                <div class="sub-urls-compact">
                  <el-tooltip
                    v-if="scope.row.universal_url"
                    content="点击复制「通用」订阅链接"
                    placement="top"
                  >
                    <el-button
                      size="small"
                      text
                      type="primary"
                      class="sub-url-btn"
                      @click="copyToClipboard(scope.row.universal_url)"
                    >
                      <el-icon><DocumentCopy /></el-icon>通用
                    </el-button>
                  </el-tooltip>
                  <el-tooltip
                    v-if="scope.row.clash_url"
                    content="点击复制「Clash」订阅链接"
                    placement="top"
                  >
                    <el-button
                      size="small"
                      text
                      type="warning"
                      class="sub-url-btn"
                      @click="copyToClipboard(scope.row.clash_url)"
                    >
                      <el-icon><DocumentCopy /></el-icon>Clash
                    </el-button>
                  </el-tooltip>
                  <el-text v-if="!scope.row.universal_url && !scope.row.clash_url" type="info" size="small">未配置</el-text>
                </div>
              </template>
            </el-table-column>
            <el-table-column 
              v-if="visibleColumns.includes('created_at')" 
              label="添加时间" 
              width="160"
              prop="created_at"
              sortable="custom"
              :sort-orders="['descending', 'ascending', null]"
            >
              <template #default="scope">
                <div class="created-time">
                  {{ formatDate(scope.row.created_at) }}
                </div>
              </template>
            </el-table-column>
            <el-table-column
              v-if="visibleColumns.includes('sub_count')"
              label="订阅次数"
              width="110"
              align="center"
              prop="apple_count"
              sortable="custom"
              :sort-orders="['descending', 'ascending', null]"
            >
              <template #default="scope">
                <div class="sub-count-stacked">
                  <div class="sub-count-row">
                    <span class="sub-count-label">通用</span>
                    <el-tag type="info" size="small">{{ scope.row.apple_count || 0 }}</el-tag>
                  </div>
                  <div class="sub-count-row">
                    <span class="sub-count-label">Clash</span>
                    <el-tag type="warning" size="small">{{ scope.row.clash_count || 0 }}</el-tag>
                  </div>
                </div>
              </template>
            </el-table-column>
            <el-table-column 
              v-if="visibleColumns.includes('online_devices')" 
              label="在线" 
              width="70" 
              align="center"
              prop="online_devices"
              sortable="custom"
              :sort-orders="['descending', 'ascending', null]"
            >
              <template #default="scope">
                <el-tooltip content="当前在线设备数" placement="top">
                  <el-tag type="success" size="small">{{ scope.row.online_devices || 0 }}</el-tag>
                </el-tooltip>
              </template>
            </el-table-column>
            <el-table-column 
              v-if="visibleColumns.includes('device_limit')" 
              label="最大设备数" 
              width="130"
              prop="device_limit"
              sortable="custom"
              :sort-orders="['descending', 'ascending', null]"
            >
              <template #default="scope">
                <div 
                  class="device-limit-section"
                  :class="{ 'device-limit-overlimit': isDeviceOverlimit(scope.row) }"
                >
                  <el-input-number
                    v-model="scope.row.device_limit"
                    :min="0"
                    :max="999"
                    size="small"
                    @change="updateDeviceLimit(scope.row)"
                    class="device-limit-input"
                  />
                  <div class="quick-device-buttons">
                    <el-button size="small" @click="addDeviceLimit(scope.row, 1)">+1</el-button>
                    <el-button size="small" @click="addDeviceLimit(scope.row, 5)">+5</el-button>
                    <el-button size="small" @click="addDeviceLimit(scope.row, 10)">+10</el-button>
                  </div>
                </div>
              </template>
            </el-table-column>
            <el-table-column
              v-if="visibleColumns.includes('notes')"
              label="备注"
              min-width="180"
              class-name="notes-column"
            >
              <template #default="scope">
                <div class="notes-input-wrapper">
                  <el-input
                    v-model="scope.row.user_notes"
                    type="textarea"
                    :rows="2"
                    placeholder="点击输入备注，自动保存"
                    class="notes-input"
                    @blur="saveSubNotes(scope.row)"
                    @input="debounceSaveSubNotes(scope.row)"
                    :maxlength="500"
                    show-word-limit
                  />
                  <div v-if="scope.row.savingNotes" class="saving-indicator">
                    <el-icon class="is-loading"><Loading /></el-icon>
                    <span>保存中...</span>
                  </div>
                  <div v-else-if="scope.row.notesSaved" class="saved-indicator">
                    <el-icon><CircleCheckFilled /></el-icon>
                    <span>已保存</span>
                  </div>
                </div>
              </template>
            </el-table-column>
            <el-table-column
              v-if="visibleColumns.includes('actions')"
              label="操作" 
              width="220" 
              fixed="right"
            >
              <template #default="scope">
                <div class="action-buttons">
                  <div class="button-row">
                    <el-button size="small" type="success" @click="goToUserBackend(scope.row)">
                      后台
                    </el-button>
                    <el-button size="small" type="primary" @click="resetSubscription(scope.row)">
                      重置
                    </el-button>
                    <el-button size="small" type="info" @click="sendSubscriptionEmail(scope.row)">
                      发送
                    </el-button>
                  </div>
                  <div class="button-row">
                    <el-button 
                      size="small" 
                      :type="scope.row.is_active ? 'warning' : 'success'"
                      @click="toggleSubscriptionStatus(scope.row)"
                    >
                      {{ scope.row.is_active ? '禁用' : '启用' }}
                    </el-button>
                    <el-button 
                      size="small" 
                      type="danger" 
                      @click="deleteUser(scope.row)"
                      :disabled="!scope.row.user?.id || scope.row.user?.id === 0 || scope.row.user?.deleted"
                    >
                      删除
                    </el-button>
                    <el-button size="small" type="danger" @click="clearUserDevices(scope.row)">
                      清理
                    </el-button>
                  </div>
                </div>
              </template>
            </el-table-column>
          </el-table>
          </div>
        </template>
        <template #default="{ item: subscription }">
          <div class="sub-card-header">
            <div class="sub-user-info">
              <el-avatar :size="36" :src="subscription.user?.avatar">
                {{ subscription.user?.username?.charAt(0)?.toUpperCase() || 'U' }}
              </el-avatar>
              <div class="sub-user-meta">
                <div class="sub-user-email">
                  <span>{{ subscription.user?.email || subscription.user?.username || '未知用户' }}</span>
                  <el-tag
                    v-if="subscription.match_type"
                    size="small"
                    style="margin-left:4px"
                    :type="subscription.match_type === 'subscription_id' || subscription.match_type === 'both' ? 'warning' : subscription.match_type === 'user_id' ? 'success' : 'info'"
                  >
                    {{ subscription.match_type === 'subscription_id' ? '订阅ID' : subscription.match_type === 'both' ? '订阅ID' : subscription.match_type === 'user_id' ? '客户ID' : '关键词' }}
                  </el-tag>
                  <el-dropdown
                    trigger="click"
                    @command="mode => updateUserLineMode(subscription.user, mode)"
                    :disabled="!subscription.user?.id || subscription.user?.deleted || lineModeSaving[subscription.user?.id]"
                  >
                    <el-tag :type="getLineTypeTagType(subscription.user)" size="small" effect="plain" class="special-user-tag line-mode-tag">
                      {{ getLineTypeTagText(subscription.user) }}
                    </el-tag>
                    <template #dropdown>
                      <el-dropdown-menu>
                        <el-dropdown-item command="normal">普通线路</el-dropdown-item>
                        <el-dropdown-item command="both" :disabled="!hasAssignedCustomNodes(subscription.user)">专线+普通线路</el-dropdown-item>
                        <el-dropdown-item command="special_only" :disabled="!hasAssignedCustomNodes(subscription.user)">仅专线</el-dropdown-item>
                      </el-dropdown-menu>
                    </template>
                  </el-dropdown>
                </div>
                <div class="sub-user-id">
                  ID: {{ subscription.user?.id || subscription.user_id || subscription.id }} · 
                  <el-tag :type="getSubscriptionStatusType(subscription.status)" size="small" effect="plain" class="compact-status-tag">
                    {{ getSubscriptionStatusText(subscription.status) }}
                  </el-tag>
                  <el-tag v-if="subscription.user?.deleted" type="danger" size="small" class="deleted-user-tag">已删除</el-tag>
                </div>
              </div>
            </div>
            <el-button size="small" type="success" plain @click="goToUserBackend(subscription)" class="sub-goto-btn">
              进入后台
            </el-button>
          </div>
          <div class="sub-section" :class="{ 'expire-time-expired': isExpired(subscription) }">
            <div class="sub-section-row">
              <span class="sub-section-icon"><el-icon><Clock /></el-icon></span>
              <span class="sub-section-label">到期时间</span>
              <span class="sub-section-value">{{ formatDate(subscription.expire_time) || '未设置' }}</span>
            </div>
            <div class="sub-btn-row">
              <el-button size="small" plain @click="addTime(subscription, 30)">+1月</el-button>
              <el-button size="small" plain @click="addTime(subscription, 90)">+3月</el-button>
              <el-button size="small" plain @click="addTime(subscription, 180)">+半年</el-button>
              <el-button size="small" plain @click="addTime(subscription, 365)">+1年</el-button>
            </div>
            <div class="sub-date-picker-row">
              <el-date-picker
                v-model="subscription.expire_time"
                type="date"
                placeholder="选择日期"
                format="YYYY-MM-DD"
                value-format="YYYY-MM-DD"
                size="small"
                @change="updateExpireTime(subscription)"
                clearable
                teleported
                popper-class="mobile-subscription-date-picker-popper"
              />
            </div>
          </div>
          <div class="sub-section" :class="{ 'device-limit-overlimit': isDeviceOverlimit(subscription) }">
            <div class="sub-section-row device-limit-row">
              <span class="sub-section-icon"><el-icon><Monitor /></el-icon></span>
              <span class="sub-section-label">设备限制</span>
              <span class="sub-section-value">{{ subscription.online_devices || 0 }} / {{ Number(subscription.device_limit) === 0 ? '0（拒绝）' : subscription.device_limit }}</span>
              <el-input-number
                :model-value="Number(subscription.device_limit) || 0"
                :min="0"
                :max="999"
                size="small"
                :title="`当前上限：${Number(subscription.device_limit) || 0}`"
                @update:model-value="(val) => onDeviceLimitInput(subscription, val)"
                class="device-limit-input-inline"
              />
            </div>
            <div class="sub-btn-row first-btn-row">
              <el-button size="small" type="danger" plain @click="clearUserDevices(subscription)">清理在线</el-button>
              <el-button size="small" plain @click="showUserDetails(subscription)">详情</el-button>
            </div>
            <div class="sub-btn-row second-btn-row">
              <el-button size="small" plain @click="addDeviceLimit(subscription, 1)">+1</el-button>
              <el-button size="small" plain @click="addDeviceLimit(subscription, 5)">+5</el-button>
              <el-button size="small" plain @click="addDeviceLimit(subscription, 10)">+10</el-button>
              <el-button size="small" plain @click="addDeviceLimit(subscription, 20)">+20</el-button>
            </div>
          </div>
          <!-- 备注：手机端之前没有入口，这里补上（输入防抖自动保存，与桌面一致） -->
          <div class="sub-section">
            <div class="sub-section-row">
              <span class="sub-section-icon"><el-icon><EditPen /></el-icon></span>
              <span class="sub-section-label">备注</span>
            </div>
            <el-input
              v-model="subscription.user_notes"
              type="textarea"
              :rows="2"
              :maxlength="500"
              show-word-limit
              placeholder="点击输入备注，自动保存"
              class="notes-input-mobile"
              @blur="saveSubNotes(subscription)"
              @input="debounceSaveSubNotes(subscription)"
            />
            <div v-if="subscription.savingNotes" class="saving-indicator-mobile">保存中...</div>
            <div v-else-if="subscription.notesSaved" class="saved-indicator-mobile">已保存</div>
          </div>
          <div class="sub-action-grid">
            <button type="button" class="sub-action-item" @click="copyToClipboard(subscription.universal_url)">
              <div class="sub-action-icon sub-action-copy"><el-icon><DocumentCopy /></el-icon></div>
              <span class="sub-action-text">复制通用</span>
            </button>
            <button type="button" class="sub-action-item" @click="copyToClipboard(subscription.clash_url)">
              <div class="sub-action-icon sub-action-link"><el-icon><Link /></el-icon></div>
              <span class="sub-action-text">复制Clash</span>
            </button>
            <button type="button" class="sub-action-item" @click="importToShadowrocket(subscription)">
              <div class="sub-action-icon sub-action-success"><el-icon><Download /></el-icon></div>
              <span class="sub-action-text">导入小火箭</span>
            </button>
            <button type="button" class="sub-action-item" @click="showQRCode(subscription)">
              <div class="sub-action-icon sub-action-neutral"><el-icon><View /></el-icon></div>
              <span class="sub-action-text">二维码</span>
            </button>
          </div>
          <div class="sub-action-grid">
            <button type="button" class="sub-action-item" @click="resetSubscription(subscription)">
              <div class="sub-action-icon sub-action-copy"><el-icon><Refresh /></el-icon></div>
              <span class="sub-action-text">重置订阅</span>
            </button>
            <button type="button" class="sub-action-item" @click="toggleSubscriptionStatus(subscription)">
              <div class="sub-action-icon" :class="subscription.is_active ? 'sub-action-danger' : 'sub-action-success'">
                <el-icon><Switch /></el-icon>
              </div>
              <span class="sub-action-text">{{ subscription.is_active ? '禁用' : '启用' }}</span>
            </button>
            <button type="button" class="sub-action-item" @click="sendSubscriptionEmail(subscription)">
              <div class="sub-action-icon sub-action-success"><el-icon><Message /></el-icon></div>
              <span class="sub-action-text">发邮件</span>
            </button>
            <button
              type="button"
              class="sub-action-item"
              @click="deleteUser(subscription)"
              :disabled="!subscription.user?.id || subscription.user?.id === 0 || subscription.user?.deleted"
            >
              <div class="sub-action-icon sub-action-danger"><el-icon><Delete /></el-icon></div>
              <span class="sub-action-text">删除用户</span>
            </button>
          </div>
        </template>
        <template #empty>
          <EmptyState
            title="暂无订阅记录"
            description="可调整筛选条件后重试"
            action-text="重置筛选"
            :loading="loading"
            @action="resetSearch"
          />
        </template>
      </ResponsiveDataView>
      <PaginationBar
        v-if="total > 0"
        v-model:current-page="currentPage"
        v-model:page-size="pageSize"
        :page-sizes="[10, 20, 50, 100]"
        :total="total"
        @size-change="handleSizeChange"
        @current-change="handleCurrentChange"
      />
    </el-card>
    <UserDetailDialog
      :visible="showUserDetailDialog"
      @update:visible="showUserDetailDialog = $event"
      @custom-nodes-updated="handleCustomNodesUpdated"
      :user="selectedUser"
      :isMobile="isMobile"
    />
    <AppDialog
      v-model="showQRDialog"
      title="订阅二维码"
      width="400px"
      mobile-width="92%"
    >
      <div class="qr-dialog-content">
        <div class="qr-code-large">
          <img :src="currentQRCode" alt="订阅二维码" />
        </div>
        <div class="qr-info">
          <p>扫描二维码即可在Shadowrocket中添加订阅</p>
          <p class="qr-tip">支持V2Ray和通用订阅格式，包含到期时间信息</p>
        </div>
      </div>
      <template #footer>
        <FormActionBar
          submit-text="下载二维码"
          cancel-text="关闭"
          @cancel="showQRDialog = false"
          @submit="downloadQRCode"
        />
      </template>
    </AppDialog>
    <AppDialog
      v-model="showColumnSettings"
      title="列设置"
      width="600px"
      mobile-width="94%"
    >
      <div class="column-settings">
        <div class="settings-header">
          <p>选择要显示的列，取消勾选将隐藏对应列：</p>
          <div class="quick-actions">
            <el-button size="small" @click="selectAllColumns">全选</el-button>
            <el-button size="small" @click="clearAllColumns">全不选</el-button>
            <el-button size="small" @click="resetToDefault">恢复默认</el-button>
          </div>
        </div>
        <el-checkbox-group v-model="visibleColumns" class="column-checkboxes">
          <div class="checkbox-row">
            <el-checkbox label="qq">用户</el-checkbox>
            <el-checkbox label="expire_time">结束时间</el-checkbox>
            <el-checkbox label="qr_code">二维码</el-checkbox>
          </div>
          <div class="checkbox-row">
            <el-checkbox label="sub_urls">订阅链接</el-checkbox>
            <el-checkbox label="created_at">添加时间</el-checkbox>
            <el-checkbox label="sub_count">订阅次数</el-checkbox>
          </div>
          <div class="checkbox-row">
            <el-checkbox label="online_devices">在线</el-checkbox>
            <el-checkbox label="device_limit">最大设备数</el-checkbox>
            <el-checkbox label="notes">备注</el-checkbox>
          </div>
          <div class="checkbox-row">
            <el-checkbox label="actions">操作</el-checkbox>
          </div>
        </el-checkbox-group>
        <div class="settings-footer">
          <p class="tip">
            <el-icon><InfoFilled /></el-icon>
            <span>提示：至少需要保留一列显示，建议保留"QQ号码"和"操作"列</span>
          </p>
        </div>
      </div>
      <template #footer>
        <FormActionBar
          submit-text="完成"
          :show-cancel="false"
          @submit="showColumnSettings = false"
        />
      </template>
    </AppDialog>
  </div>
</template>
<script>
import { ref, reactive, onMounted, onUnmounted, computed, watch, onActivated} from 'vue'
import { useRoute } from 'vue-router'
import { ElMessage } from '@/utils/elementPlusServices'
import { unwrapList, apiErrorMessage } from '@/utils/format'
import {
  Download, Delete, Setting, Apple, Monitor, ArrowDown, View, Refresh, HomeFilled,
  Search, Filter, Clock, Sort, Operation, Link, DocumentCopy, User, Message, Switch, Connection,
  Check, Close, Loading, CircleCheckFilled, InfoFilled, EditPen
} from '@element-plus/icons-vue'
import { adminAPI } from '@/utils/api'
import { secureStorage } from '@/utils/api'
import { safeNavigate } from '@/utils/safeOpen'
import { EMPTY_UNKNOWN, formatLocation, formatDateTimeSafe } from '@/utils/date'
import { getDeviceTypeColor as getDeviceTypeTag, getDeviceTypeName as getDeviceTypeText, truncateText } from '@/utils/device'
import { copyToClipboard as copyText } from '@/utils/textSelection'
import { getSubscriptionStatusType, getSubscriptionStatusText } from '@/utils/statusMaps'
import { useMobile } from '@/composables/useMobile'
import { debounce } from '@/composables/useDebounce'
import { confirmWarning, confirmDelete, confirmReset, confirmClear } from '@/utils/confirmAction'
import PaginationBar from '@/components/PaginationBar.vue'
import AppDialog from '@/components/AppDialog.vue'
import FormActionBar from '@/components/FormActionBar.vue'
import EmptyState from '@/components/EmptyState.vue'
import ResponsiveDataView from '@/components/ResponsiveDataView.vue'
import dayjs from 'dayjs'
import timezone from 'dayjs/plugin/timezone'
import UserDetailDialog from './components/UserDetailDialog.vue'
dayjs.extend(timezone)

const LOGIN_HANDOFF_STORAGE_PREFIX = 'cboard_login_handoff_'
const LOGIN_HANDOFF_TTL = 5 * 60 * 1000
const ACCESS_TOKEN_TTL = 60 * 60 * 1000
const USER_SESSION_TTL = 30 * 24 * 60 * 60 * 1000

export default {
  name: 'AdminSubscriptions',
  components: {
    Download, Delete, Setting, Apple, Monitor, ArrowDown, View, Refresh, HomeFilled,
    Search, Clock, Sort, Operation, Link, DocumentCopy, User, Message, Switch, Connection,
    Check, Close, Loading, CircleCheckFilled, InfoFilled, UserDetailDialog, PaginationBar, AppDialog, FormActionBar,
    EmptyState, ResponsiveDataView
  },
  setup() {
    const route = useRoute()
    const loading = ref(false)
    const subscriptions = ref([])
    const selectedSubscriptions = ref([])
    const batchOperating = ref(false)
    const currentPage = ref(1)
    const pageSize = ref(10)
    const total = ref(0)
    const searchQuery = ref('')
    const currentSort = ref('add_time_desc')
    const searchForm = reactive({
      keyword: '',
      status: '',
      line_type: ''
    })
    const showUserDetailDialog = ref(false)
    const showQRDialog = ref(false)
    const showColumnSettings = ref(false)
    const selectedUser = ref(null)
    const currentQRCode = ref('')
    const COLUMN_SETTINGS_KEY = 'admin_subscriptions_visible_columns'
    const defaultVisibleColumns = [
      'qq', 'expire_time', 'qr_code', 'sub_urls',
      'created_at', 'sub_count', 'online_devices',
      'device_limit', 'notes', 'actions'
    ]
    const loadColumnSettings = () => {
      try {
        const saved = localStorage.getItem(COLUMN_SETTINGS_KEY)
        if (saved) {
          let parsed = JSON.parse(saved)
          if (parsed.includes('apple_count') || parsed.includes('clash_count')) {
            parsed = parsed.filter(col => col !== 'apple_count' && col !== 'clash_count')
            if (!parsed.includes('sub_count')) parsed.push('sub_count')
          }
          if (parsed.includes('universal_url') || parsed.includes('clash_url')) {
            parsed = parsed.filter(col => col !== 'universal_url' && col !== 'clash_url')
            if (!parsed.includes('sub_urls')) parsed.push('sub_urls')
          }
          if (!parsed.includes('notes')) parsed.push('notes')
          const validColumns = parsed.filter(col => defaultVisibleColumns.includes(col))
          if (validColumns.length > 0) {
            return validColumns
          }
        }
      } catch (error) {
      }
      return defaultVisibleColumns
    }
    const saveColumnSettings = (columns) => {
      try {
        localStorage.setItem(COLUMN_SETTINGS_KEY, JSON.stringify(columns))
      } catch (error) {
      }
    }
    const visibleColumns = ref(loadColumnSettings())
    const tableRef = ref(null)
    const userDevices = ref([])
    const loadingDevices = ref(false)
    const deletingDevice = ref(null)
    const lineModeSaving = ref({})
    // 订阅卡片头部的用户名：user 对象 → 顶层字段 → 兜底文案
    const subUserName = (row) => {
      const u = row?.user
      if (u?.username) return u.username
      if (u?.email) return u.email
      if (row?.username) return row.username
      if (row?.email) return row.email
      return row?.user_id ? `用户 #${row.user_id}` : '未知用户'
    }
    const mobileSubscriptionFields = computed(() => [
      { key: 'user', label: '用户' },
      { key: 'expire_time', label: '到期时间' },
      { key: 'device_limit', label: '设备限制' },
      // 手机端也要能写备注：之前只在桌面表格里有备注列，手机上完全没有入口
      { key: 'notes', label: '备注', fullWidth: true },
      { key: 'actions', label: '操作' }
    ])
    const currentSortText = computed(() => {
      const sortMap = {
        'add_time_desc': '添加时间 (降序)',
        'add_time_asc': '添加时间 (升序)',
        'expire_time_desc': '到期时间 (降序)',
        'expire_time_asc': '到期时间 (升序)',
        'device_count_desc': '设备数量 (降序)',
        'device_count_asc': '设备数量 (升序)',
        'apple_count_desc': '通用订阅次数 (降序)',
        'apple_count_asc': '通用订阅次数 (升序)',
        'online_devices_desc': '在线设备 (降序)',
        'online_devices_asc': '在线设备 (升序)',
        'device_limit_desc': '最大设备数 (降序)',
        'device_limit_asc': '最大设备数 (升序)'
      }
      return sortMap[currentSort.value] || '添加时间 (降序)'
    })
    const loadSubscriptions = async () => {
      loading.value = true
      try {
        if (searchForm.keyword && !searchQuery.value) {
          searchQuery.value = searchForm.keyword
        }
        const params = {
          page: currentPage.value,
          size: pageSize.value,
          search: searchForm.keyword || searchQuery.value,
          sort: currentSort.value
        }
        // 精确用户过滤（来自实时动态的跳转）：后端有 user_id 时不走模糊搜索
        if (userFilter.value?.id) {
          params.user_id = userFilter.value.id
        }
        if (searchForm.status) {
          params.status = searchForm.status
        }
        if (searchForm.line_type) {
          params.line_type = searchForm.line_type
        }
        const response = await adminAPI.getSubscriptions(params)
        if (response.data?.success !== false) {
          const subscriptionList = unwrapList(response)
          subscriptions.value = subscriptionList.map(sub => {
            const mapped = {
              ...sub,
              is_active: sub.is_active === true || sub.is_active === 1 || sub.is_active === '1',
              device_limit: Number(sub.device_limit) || 0,
              expire_time: sub.expire_time || '',
              user_notes: sub.user?.notes || '',
              savingNotes: false,
              notesSaved: false
            }
            // 预计算二维码 URL，避免模板每次渲染重复计算
            const uid = sub.user?.id || sub.user_id
            if (uid) subOriginalNotes.set(uid, mapped.user_notes)
            return mapped
          })
          total.value = response.data?.data?.total || 0
          } else {
          ElMessage.error('加载订阅列表失败')
        }
      } catch (error) {
        ElMessage.error('加载订阅列表失败')
      } finally {
        loading.value = false
      }
    }
    const searchSubscriptions = () => {
      searchQuery.value = searchForm.keyword
      currentPage.value = 1
      loadSubscriptions()
    }
    const debouncedSearchSubscriptions = debounce(searchSubscriptions, 500)
    const resetSearch = () => {
      searchForm.keyword = ''
      searchForm.status = ''
      searchForm.line_type = ''
      searchQuery.value = ''
      clearUserFilter() // 精确用户过滤（来自实时动态跳转）也一并清掉
      currentPage.value = 1
      loadSubscriptions()
    }
    // 清除「仅看某个用户」的精确过滤，并回到普通列表
    const clearUserFilter = () => {
      if (!userFilter.value) return
      userFilter.value = null
      loadSubscriptions()
    }
    const handleStatusFilter = (status) => {
      searchForm.status = status
      currentPage.value = 1
      loadSubscriptions()
    }
    const handleLineTypeFilter = (lineType) => {
      searchForm.line_type = lineType
      currentPage.value = 1
      loadSubscriptions()
    }
    const getStatusFilterText = () => {
      const statusMap = {
        '': '状态筛选',
        'active': '活跃',
        'expired': '已过期'
      }
      return statusMap[searchForm.status] || '状态筛选'
    }
    const getLineTypeFilterText = () => {
      const lineTypeMap = {
        '': '线路',
        normal: '普通线路',
        special_only: '仅专线',
        special_with_normal: '专线+普通'
      }
      return lineTypeMap[searchForm.line_type] || '线路'
    }
    const getLineTypeTagText = (user) => {
      const mode = getUserLineMode(user)
      if (mode === 'normal') return '普通线路'
      if (mode === 'special_only') return '仅专线'
      return '专线+普通'
    }
    const getLineTypeTagType = (user) => {
      const mode = getUserLineMode(user)
      if (mode === 'normal') return 'info'
      return mode === 'special_only' ? 'danger' : 'warning'
    }
    const hasAssignedCustomNodes = (user) => {
      return Boolean(user?.is_special_node_user) || Number(user?.custom_node_count || 0) > 0
    }
    const getUserLineMode = (user) => {
      if (user?.special_node_subscription_type === 'special_only') return 'special_only'
      if (user?.special_node_subscription_type === 'both' && hasAssignedCustomNodes(user)) return 'both'
      return 'normal'
    }
    const updateUserLineMode = async (user, mode) => {
      if (!user?.id) return
      if (mode !== 'normal' && !hasAssignedCustomNodes(user)) {
        ElMessage.warning('请先给用户分配专线节点')
        return
      }
      if (getUserLineMode(user) === mode) return
      lineModeSaving.value[user.id] = true
      try {
        await adminAPI.updateUser(user.id, { special_node_subscription_type: mode })
        ElMessage.success('线路模式已更新')
        await loadSubscriptions()
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '线路模式更新失败'))
      } finally {
        lineModeSaving.value[user.id] = false
      }
    }
    const handleCustomNodesUpdated = async () => {
      await loadSubscriptions()
    }
    const handleSortCommand = (command) => {
      currentSort.value = command
      loadSubscriptions()
    }
    const clearSort = () => {
      currentSort.value = 'add_time_desc'
      loadSubscriptions()
    }
    const handleActionCommand = (command) => {
      switch (command) {
        case 'export':
          exportSubscriptions()
          break
        case 'clearDevices':
          clearAllDevices()
          break
        case 'columnSettings':
          showColumnSettings.value = true
          break
      }
    }
    const updateExpireTime = async (subscription) => {
      if (!subscription || !subscription.id) return
      try {
        await adminAPI.updateSubscription(subscription.id, {
          expire_time: subscription.expire_time
        })
        ElMessage.success('到期时间更新成功')
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '更新到期时间失败'))
        loadSubscriptions()
      }
    }
    const addTime = async (subscription, days) => {
      if (!subscription || !subscription.id) return
      try {
        const now = dayjs().tz('Asia/Shanghai')
        let baseDate
        if (subscription.expire_time) {
          const currentExpire = dayjs(subscription.expire_time).tz('Asia/Shanghai')
          if (currentExpire.isAfter(now)) {
            baseDate = currentExpire
          } else {
            baseDate = now
          }
        } else {
          baseDate = now
        }
        if (!baseDate.isValid()) {
          baseDate = now
        }
        const newDate = baseDate.add(days, 'day')
        subscription.expire_time = newDate.format('YYYY-MM-DD')
        await updateExpireTime(subscription)
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '添加时间失败'))
        loadSubscriptions()
      }
    }
    // 设备限制输入：显式写回 number，再走保存。
    // 不用 v-model 是因为 el-input-number 内部值为 null/NaN 时会把输入框清空，
    // 卡片上就看不到客户当前的上限（用户反馈"原本的数量不显示"）。
    const onDeviceLimitInput = (subscription, val) => {
      const num = Number(val)
      subscription.device_limit = Number.isFinite(num) ? num : 0
      if (subscription.device_limit < 0) subscription.device_limit = 0
      if (subscription.device_limit > 999) subscription.device_limit = 999
      updateDeviceLimit(subscription)
    }
    const updateDeviceLimit = async (subscription) => {
      if (!subscription || !subscription.id) return
      try {
        await adminAPI.updateSubscription(subscription.id, {
          device_limit: subscription.device_limit
        })
        ElMessage.success('设备限制更新成功')
        window.dispatchEvent(new CustomEvent('subscription-device-limit-updated', {
          detail: { subscriptionId: subscription.id, deviceLimit: subscription.device_limit }
        }))
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '更新设备限制失败'))
        loadSubscriptions()
      }
    }
    const addDeviceLimit = async (subscription, count) => {
      try {
        const newLimit = Math.max(0, (subscription.device_limit || 0) + count)
        subscription.device_limit = newLimit
        await updateDeviceLimit(subscription)
      } catch (error) {
        ElMessage.error('修改设备限制失败')
        }
    }
    const isExpired = (subscription) => {
      if (!subscription || !subscription.expire_time) return false
      const expireDate = dayjs(subscription.expire_time).tz('Asia/Shanghai')
      if (!expireDate.isValid()) return false
      return expireDate.isBefore(dayjs().tz('Asia/Shanghai'), 'day')
    }
    const isDeviceOverlimit = (subscription) => {
      const onlineDevices = subscription.online_devices || 0
      const deviceLimit = subscription.device_limit || 0
      return deviceLimit > 0 && onlineDevices >= deviceLimit
    }
    const generateQRCode = (subscription) => {
      if (!subscription) return ''
      if (subscription.qrcodeUrl) {
        const qrData = subscription.qrcodeUrl
        const qrSize = isMobile.value ? '400x400' : '200x200'
        return `https://api.qrserver.com/v1/create-qr-code/?size=${qrSize}&data=${encodeURIComponent(qrData)}&ecc=M&margin=10`
      }
      let qrData = ''
      if (subscription.universal_url) {
        const universalUrl = subscription.universal_url
        const encodedUrl = btoa(universalUrl)
        let expiryDisplayName = ''
        if (subscription.expire_time) {
          const expireDate = dayjs(subscription.expire_time).tz('Asia/Shanghai')
          expiryDisplayName = `${subscription.id} ｜ 到期时间 ${expireDate.format('YYYY-MM-DD HH:mm:ss')}`
        } else {
          expiryDisplayName = subscription.subscription_url || '订阅'
        }
        qrData = `sub://${encodedUrl}#${encodeURIComponent(expiryDisplayName)}`
      } else if (subscription.subscription_url) {
        const baseUrl = window.location.origin
        const subscriptionUrl = `${baseUrl}/api/v1/subscriptions/ssr/${subscription.subscription_url}`
        const encodedUrl = btoa(subscriptionUrl)
        let expiryDisplayName = ''
        if (subscription.expire_time) {
          const expireDate = new Date(subscription.expire_time)
          const year = expireDate.getFullYear()
          const month = String(expireDate.getMonth() + 1).padStart(2, '0')
          const day = String(expireDate.getDate()).padStart(2, '0')
          expiryDisplayName = `${subscription.id} ｜ 到期时间 ${year}-${month}-${day}`
        } else {
          expiryDisplayName = subscription.subscription_url
        }
        qrData = `sub://${encodedUrl}#${encodeURIComponent(expiryDisplayName)}`
      } else {
        return ''
      }
      const qrSize = isMobile.value ? '400x400' : '200x200'
      return `https://api.qrserver.com/v1/create-qr-code/?size=${qrSize}&data=${encodeURIComponent(qrData)}&ecc=M&margin=10`
    }
    const showQRCode = (subscription) => {
      if (subscription.subscription_url || subscription.universal_url) {
        currentQRCode.value = generateQRCode(subscription)
        showQRDialog.value = true
      }
    }
    const downloadQRCode = () => {
      const link = document.createElement('a')
      link.href = currentQRCode.value
      link.download = 'subscription-qr.png'
      link.click()
    }
    const formatExpireDate = (expireTime) => {
      if (!expireTime) return '未设置'
      const date = dayjs(expireTime).tz('Asia/Shanghai')
      if (!date.isValid()) return '未设置'
      const year = date.year()
      const month = String(date.month() + 1).padStart(2, '0')
      const day = String(date.date()).padStart(2, '0')
      return `${year}-${month}-${day}`
    }
    const importToShadowrocket = (subscription) => {
      if (!subscription.subscription_url && !subscription.universal_url) {
        ElMessage.warning('该订阅没有可用的订阅地址')
        return
      }
      let subscriptionUrl = ''
      if (subscription.qrcodeUrl) {
        const match = subscription.qrcodeUrl.match(/sub:\/\/([^#]+)/)
        if (match) {
          subscriptionUrl = atob(match[1])
        } else {
          subscriptionUrl = subscription.universal_url || subscription.subscription_url
        }
      } else if (subscription.universal_url) {
        subscriptionUrl = subscription.universal_url
      } else if (subscription.subscription_url) {
        const baseUrl = window.location.origin
        subscriptionUrl = `${baseUrl}/api/v1/subscriptions/ssr/${subscription.subscription_url}`
      }
      if (!subscriptionUrl) {
        ElMessage.error('无法生成订阅链接')
        return
      }
      try {
        const encodedUrl = btoa(subscriptionUrl)
        let expiryDisplayName = ''
        if (subscription.expire_time) {
          expiryDisplayName = formatExpireDate(subscription.expire_time)
        } else {
          expiryDisplayName = '订阅'
        }
        const subLink = `sub://${encodedUrl}#${encodeURIComponent(expiryDisplayName)}`
        safeNavigate(subLink, { allowAppProtocols: true })
        setTimeout(() => {
          copyToClipboard(subscriptionUrl)
          ElMessage.success('已复制订阅链接到剪贴板，请在 Shadowrocket 中手动添加')
        }, 500)
      } catch (error) {
        copyToClipboard(subscriptionUrl)
        ElMessage.success('已复制订阅链接到剪贴板，请在 Shadowrocket 中手动添加')
      }
    }
    const showUserDetails = async (subscription) => {
      try {
        const userResponse = await adminAPI.getUserDetails(subscription.user.id)
        if (userResponse.data && userResponse.data.success) {
          selectedUser.value = userResponse.data.data
          showUserDetailDialog.value = true
        } else {
          throw new Error(userResponse.data?.message || '获取用户详情失败')
        }
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '加载用户详情失败'))
      }
    }
    const loadUserDevices = async () => {
      if (!selectedUser.value?.id) {
        userDevices.value = []
        return
      }
      loadingDevices.value = true
      try {
        const subscriptionId = selectedUser.value.id
        const response = await adminAPI.getSubscriptionDevices(subscriptionId)
        if (response && response.data) {
          const responseData = response.data
          let devices = []
          if (responseData.data && responseData.data.devices && Array.isArray(responseData.data.devices)) {
            devices = responseData.data.devices
          } else if (responseData.data && Array.isArray(responseData.data)) {
            devices = responseData.data
          } else if (responseData.devices && Array.isArray(responseData.devices)) {
            devices = responseData.devices
          } else if (Array.isArray(responseData)) {
            devices = responseData
          }
          userDevices.value = devices.map(device => {
            return {
              id: device.id,
              device_name: device.device_name || device.name || '未知设备',
              device_type: device.device_type || device.type || 'unknown',
              ip_address: device.ip_address || device.ip || '-',
              location: device.location || '', // 添加归属地字段
              os_name: device.os_name || '-',
              os_version: device.os_version || '',
              last_seen: device.last_seen || device.last_access || null,
              last_access: device.last_access || device.last_seen || null,
              access_count: device.access_count || 0,
              is_active: device.is_active !== false,
              is_allowed: device.is_allowed !== false,
              user_agent: device.user_agent || '',
              software_name: device.software_name || '',
              software_version: device.software_version || '',
              device_model: device.device_model || '',
              device_brand: device.device_brand || '',
              created_at: device.created_at || null
            }
          })
          if (selectedUser.value) {
            selectedUser.value.online_devices = userDevices.value.length
            selectedUser.value.current_devices = userDevices.value.length
          }
        } else {
          userDevices.value = []
          ElMessage.warning('获取设备列表失败: 响应格式不正确')
          if (selectedUser.value) {
            selectedUser.value.online_devices = 0
            selectedUser.value.current_devices = 0
          }
        }
      } catch (error) {
        if (process.env.NODE_ENV === 'development') {
          console.error('加载设备列表失败:', error)
        }
        userDevices.value = []
        ElMessage.error(apiErrorMessage(error, '加载设备列表失败'))
        if (selectedUser.value) {
          selectedUser.value.online_devices = 0
          selectedUser.value.current_devices = 0
        }
      } finally {
        loadingDevices.value = false
      }
    }
    const deleteDevice = async (device) => {
      try {
        await confirmDelete('设备', 1, {
          message: `确定要删除设备 "${device.device_name || '未知设备'}" 吗？删除后该设备将无法继续使用订阅，此操作不可恢复。`
        })
        deletingDevice.value = device.id
        const response = await adminAPI.removeDevice(device.id)
        if (response.data && response.data.success) {
          ElMessage.success('设备删除成功')
          await loadUserDevices()
          await loadSubscriptions()
          if (selectedUser.value) {
            selectedUser.value.online_devices = (selectedUser.value.online_devices || 1) - 1
            selectedUser.value.current_devices = (selectedUser.value.current_devices || 1) - 1
          }
        } else {
          throw new Error(response.data?.message || '删除设备失败')
        }
      } catch (error) {
        if (error !== 'cancel') {
          ElMessage.error(apiErrorMessage(error, '删除设备失败'))
        }
      } finally {
        deletingDevice.value = null
      }
    }
    const getResetTypeTag = (type) => {
      const typeMap = {
        'manual': 'primary',
        'automatic': 'info',
        'admin': 'warning',
        'system': 'success'
      }
      return typeMap[type] || 'info'
    }
    const getResetTypeText = (type) => {
      const typeMap = {
        'manual': '手动重置',
        'automatic': '自动重置',
        'admin': '管理员重置',
        'system': '系统重置'
      }
      return typeMap[type] || type || '未知'
    }
    const getResetByTag = (by) => {
      const byMap = {
        'user': 'primary',
        'admin': 'warning',
        'system': 'success'
      }
      return byMap[by] || 'info'
    }
    const getResetByText = (by) => {
      const byMap = {
        'user': '用户',
        'admin': '管理员',
        'system': '系统'
      }
      return byMap[by] || by || '未知'
    }
    const copyToClipboard = async (text) => {
      return copyText(text, '订阅链接已复制到剪贴板')
    }
    const openUserBackendWindow = () => {
      if (typeof window === 'undefined') return null
      try {
        const userWindow = window.open('', '_blank')
        if (!userWindow) return null
        try {
          userWindow.document.title = '正在打开用户后台'
          const body = userWindow.document.body
          if (body) {
            body.textContent = '正在打开用户后台...'
            body.style.fontFamily = '-apple-system, BlinkMacSystemFont, Segoe UI, sans-serif'
            body.style.padding = '32px'
            body.style.color = '#303133'
          }
        } catch (_) {}
        return userWindow
      } catch (error) {
        if (process.env.NODE_ENV === 'development') {
          console.warn('打开用户后台新标签页失败:', error)
        }
        return null
      }
    }

    const buildSecureStorageRecord = (value, maxAge) => ({
      value,
      expiry: Date.now() + maxAge,
      timestamp: Date.now()
    })

    const writeUserBackendHandoffWindow = (userWindow, sessionData) => {
      if (!userWindow || userWindow.closed) return false
      try {
        const storagePayload = {
          token: buildSecureStorageRecord(sessionData.token, ACCESS_TOKEN_TTL),
          user: buildSecureStorageRecord(sessionData.user, USER_SESSION_TTL),
          refreshToken: sessionData.refreshToken
            ? buildSecureStorageRecord(sessionData.refreshToken, USER_SESSION_TTL)
            : null
        }
        const payloadJson = JSON.stringify(storagePayload).replace(/</g, '\\u003c')
        const html = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>正在打开用户后台</title>
  <style>
/* 手机端备注输入框（与用户列表保持同一套样式） */
.notes-input-wrapper-mobile { position: relative; width: 100%; margin-top: 8px; }
.notes-input-mobile { width: 100%; }
.notes-input-mobile :deep(.el-textarea__inner) {
  border: 1px solid #e4e7ed; border-radius: 6px; padding: 6px 8px;
  font-size: 12px; line-height: 1.5; min-height: 44px; background-color: #fff;
  transition: border-color 0.2s, background-color 0.2s; touch-action: manipulation;
}
.notes-input-mobile :deep(.el-textarea__inner:hover) { border-color: #c0c4cc; background: #fbfdff; }
.notes-input-mobile :deep(.el-textarea__inner:focus) { border-color: #409eff; background: #fff; outline: none; }
.notes-input-mobile :deep(.el-input__count) { background: transparent; color: #909399; font-size: 12px; }
.saving-indicator-mobile, .saved-indicator-mobile {
  position: absolute; right: 12px; top: 10px; display: flex; align-items: center; gap: 4px;
  font-size: 12px; color: #909399; pointer-events: none; z-index: 10;
  background: rgba(255,255,255,0.9); padding: 2px 6px; border-radius: 4px;
}
.saving-indicator-mobile { color: #409eff; }
.saved-indicator-mobile { color: #67c23a; }

    body { margin: 0; min-height: 100vh; display: grid; place-items: center; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; color: #303133; background: #f6f8fb; }
    main { text-align: center; line-height: 1.8; }
  </style>
</head>
<body>
  <main>
    <strong>正在打开用户后台</strong>
    <div>请稍候...</div>
  </main>
  <script>
    (function () {
      var payload = ${payloadJson};
      sessionStorage.setItem('cboard_secure_user_token', JSON.stringify(payload.token));
      sessionStorage.setItem('cboard_secure_user_data', JSON.stringify(payload.user));
      if (payload.refreshToken) {
        sessionStorage.setItem('cboard_secure_user_refresh_token', JSON.stringify(payload.refreshToken));
      }
      sessionStorage.removeItem('cboard_secure_logout_marker_user');
      sessionStorage.removeItem('cboard_secure_logout_marker');
      localStorage.removeItem('cboard_secure_user_token');
      localStorage.removeItem('cboard_secure_user_data');
      localStorage.removeItem('cboard_secure_user_refresh_token');
      try { window.opener = null; } catch (_) {}
      window.location.replace('/dashboard');
    })();
  <\/script>
</body>
</html>`
        userWindow.document.open()
        userWindow.document.write(html)
        userWindow.document.close()
        return true
      } catch (error) {
        if (process.env.NODE_ENV === 'development') {
          console.warn('写入用户后台新标签页失败:', error)
        }
        return false
      }
    }

    const closeUserBackendWindow = (userWindow) => {
      if (!userWindow) return
      try {
        if (!userWindow.closed) userWindow.close()
      } catch (_) {}
    }

    const normalizeLoginAsResponse = (response) => {
      const payload = response?.data?.data || response?.data || {}
      const accessToken = payload.access_token || payload.token
      const refreshToken = payload.refresh_token || payload.refreshToken
      const user = payload.user || payload.user_data || payload.data?.user
      return { accessToken, refreshToken, user }
    }

    const persistUserBackendSession = ({ accessToken, refreshToken, user }) => {
      const userData = { ...user, is_admin: false }
      secureStorage.set('user_token', accessToken, true, ACCESS_TOKEN_TTL)
      secureStorage.set('user_data', userData, true, USER_SESSION_TTL)
      if (refreshToken) {
        secureStorage.set('user_refresh_token', refreshToken, true, USER_SESSION_TTL)
      }
      secureStorage.remove('logout_marker_user')
      secureStorage.remove('logout_marker')
      return userData
    }

    const shouldUseCurrentTabForUserBackend = () => {
      if (typeof window === 'undefined') return true
      const viewportWidth = window.innerWidth || document.documentElement?.clientWidth || 0
      const coarsePointer = window.matchMedia?.('(pointer: coarse)').matches
      return viewportWidth <= 768 || (coarsePointer && viewportWidth <= 1024)
    }

    const goToUserBackend = async (subscription) => {
      let userBackendWindow = null
      let keepUserBackendWindow = false
      try {
        const userId = subscription.user?.id || subscription.user_id
        if (!userId || userId === 0) {
          ElMessage.warning('无法进入：用户信息不存在或已被删除')
          return
        }
        const userName = subscription.user?.username || subscription.user?.email || subscription.username || subscription.email || '未知用户'
        await confirmWarning(`确定要以用户 ${userName} 的身份登录吗？将跳转到用户后台。`, {
          title: '确认登录',
          type: 'info',
          confirmButtonText: '确认登录'
        })
        if (!shouldUseCurrentTabForUserBackend()) {
          userBackendWindow = openUserBackendWindow()
        }
        const response = await adminAPI.loginAsUser(userId)
        if (!response.data) {
          ElMessage.error('登录失败：服务器未返回数据')
          return
        }
        if (response.data.success === false) {
          ElMessage.error(response.data.message || '登录失败')
          return
        }
        const loginSession = normalizeLoginAsResponse(response)
        if (!loginSession.accessToken || !loginSession.user) {
          ElMessage.error('登录失败：服务器返回数据不完整')
          return
        }
        const userData = persistUserBackendSession(loginSession)
        const sessionKey = `user_login_${Date.now()}`
        const sessionData = {
          token: loginSession.accessToken,
          refreshToken: loginSession.refreshToken,
          user: userData,
          storage: 'session',
          timestamp: Date.now()
        }
        const handoffPayload = JSON.stringify(sessionData)
        sessionStorage.setItem(sessionKey, handoffPayload)
        localStorage.setItem(`${LOGIN_HANDOFF_STORAGE_PREFIX}${sessionKey}`, handoffPayload)
        setTimeout(() => {
          localStorage.removeItem(`${LOGIN_HANDOFF_STORAGE_PREFIX}${sessionKey}`)
        }, LOGIN_HANDOFF_TTL)
        const dashboardUrl = window.location.origin + '/dashboard'
        const finalUrl = `${dashboardUrl}?sessionKey=${sessionKey}`
        if (userBackendWindow) {
          ElMessage.success('正在打开用户后台...')
          const handoffWritten = writeUserBackendHandoffWindow(userBackendWindow, sessionData)
          if (!handoffWritten) {
            userBackendWindow.location.replace(finalUrl)
          }
          keepUserBackendWindow = true
        } else {
          ElMessage.success('当前浏览器不支持新标签页，正在当前页面进入用户后台...')
          safeNavigate(finalUrl)
        }
      } catch (error) {
        if (error !== 'cancel') {
          if (process.env.NODE_ENV === 'development') {
            console.error('登录失败:', error)
          }
          const errorMessage = apiErrorMessage(error, '登录失败')
          ElMessage.error(errorMessage)
        }
      } finally {
        if (!keepUserBackendWindow) {
          closeUserBackendWindow(userBackendWindow)
        }
      }
    }
    const resetSubscription = async (subscription) => {
      try {
        const userId = subscription.user?.id || subscription.user_id
        if (!userId || userId === 0) {
          ElMessage.warning('无法重置：用户信息不存在或已被删除')
          return
        }
        await confirmReset('用户订阅地址', {
          message: '确定要重置该用户的订阅地址吗？重置后旧订阅地址会失效，所有设备需要重新订阅。',
          type: 'warning'
        })
        await adminAPI.resetUserSubscription(userId)
        ElMessage.success('订阅地址重置成功')
        loadSubscriptions()
        if (selectedUser.value && (selectedUser.value.user?.id === userId || selectedUser.value.user_id === userId)) {
          await loadUserDevices()
        }
      } catch (error) {
        if (error !== 'cancel') {
          const errorMsg = apiErrorMessage(error, '重置订阅失败')
          ElMessage.error(`重置订阅失败: ${errorMsg}`)
        }
      }
    }
    const sendingEmailMap = new Map()
    const sendSubscriptionEmail = async (subscription) => {
      const userId = subscription.user?.id || subscription.user_id
      if (!userId || userId === 0) {
        ElMessage.warning('无法发送：用户信息不存在或已被删除')
        return
      }
      if (sendingEmailMap.has(userId)) {
        ElMessage.warning('邮件正在发送中，请勿重复点击')
        return
      }
      sendingEmailMap.set(userId, true)
      try {
        const response = await adminAPI.sendSubscriptionEmail(userId)
        if (response && response.data) {
          if (response.data.success === false) {
            ElMessage.error(response.data.message || '发送订阅邮件失败')
          } else {
            ElMessage.success(response.data.message || '订阅邮件发送成功')
          }
        } else {
          ElMessage.success('订阅邮件已加入发送队列')
        }
      } catch (error) {
        const errorMessage = apiErrorMessage(error, '发送订阅邮件失败')
        ElMessage.error(errorMessage)
        console.error('发送订阅邮件失败:', error)
      } finally {
        setTimeout(() => {
          sendingEmailMap.delete(userId)
        }, 3000)
      }
    }
    const toggleSubscriptionStatus = async (subscription) => {
      try {
        const newStatus = !subscription.is_active
        await adminAPI.updateSubscription(subscription.id, {
          is_active: newStatus
        })
        subscription.is_active = newStatus
        ElMessage.success(`订阅已${newStatus ? '启用' : '禁用'}`)
      } catch (error) {
        ElMessage.error('更新订阅状态失败')
        }
    }
    const deleteUser = async (subscription) => {
      const userId = subscription.user?.id || subscription.user_id
      if (!userId || userId === 0) {
        ElMessage.warning('无法删除：用户信息不存在或已被删除')
        return
      }
      if (subscription.user?.deleted) {
        ElMessage.warning('该用户已被删除，无法再次删除')
        return
      }
      try {
        await confirmDelete('用户', 1, {
          message: '确定要删除该用户吗？这将删除用户的所有信息，包括设备记录、账号信息、邮件信息、UA记录等。此操作不可恢复！'
        })
        await adminAPI.deleteUser(userId)
        ElMessage.success('用户删除成功')
        loadSubscriptions()
      } catch (error) {
        if (error !== 'cancel') {
          const errorMsg = apiErrorMessage(error, '删除用户失败')
          ElMessage.error(`删除用户失败: ${errorMsg}`)
        }
      }
    }
    const clearUserDevices = async (subscription) => {
      try {
        const userId = subscription.user?.id || subscription.user_id
        if (!userId || userId === 0) {
          ElMessage.warning('无法清理：用户信息不存在或已被删除')
          return
        }
        await confirmClear('该用户的在线设备', {
          message: '确定要清理该用户的在线设备吗？这将清除所有设备记录和 UA 记录。',
          confirmButtonText: '确认清理'
        })
        await adminAPI.clearUserDevices(userId)
        ElMessage.success('设备清理成功')
        await loadSubscriptions()
        if (selectedUser.value && (selectedUser.value.user?.id === userId || selectedUser.value.user_id === userId)) {
          await loadUserDevices()
        }
      } catch (error) {
        if (error !== 'cancel') {
          const errorMsg = apiErrorMessage(error, '清理设备失败')
          ElMessage.error(`清理设备失败: ${errorMsg}`)
        }
      }
    }
    const clearAllDevices = async () => {
      try {
        await confirmWarning('确定要清理当前列表中所有用户的设备吗？这将清除这些订阅对应的设备记录。', {
          title: '确认批量清理',
          confirmButtonText: '确认清理'
        })
        const subscriptionIds = subscriptions.value.map(sub => sub.id)
        if (subscriptionIds.length === 0) {
          ElMessage.warning('没有可清理的订阅')
          return
        }
        await adminAPI.batchClearDevices({ subscription_ids: subscriptionIds })
        ElMessage.success('批量清理设备成功')
        loadSubscriptions()
      } catch (error) {
        if (error !== 'cancel') {
          const errorMsg = apiErrorMessage(error, '批量清理设备失败')
          ElMessage.error(`批量清理设备失败: ${errorMsg}`)
        }
      }
    }
    const subNotesSaveTimers = new Map()
    const subNotesSavedTimers = new Map()
    const subOriginalNotes = new Map()
    const clearSubNotesTimers = () => {
      subNotesSaveTimers.forEach(timer => clearTimeout(timer))
      subNotesSaveTimers.clear()
      subNotesSavedTimers.forEach(timer => clearTimeout(timer))
      subNotesSavedTimers.clear()
    }
    const saveSubNotes = async (row) => {
      const userId = row.user?.id || row.user_id
      if (!userId || userId === 0) return
      const currentNotes = row.user_notes || ''
      const original = subOriginalNotes.get(userId) || ''
      if (currentNotes === original) { row.savingNotes = false; return }
      if (subNotesSaveTimers.has(userId)) { clearTimeout(subNotesSaveTimers.get(userId)); subNotesSaveTimers.delete(userId) }
      row.savingNotes = true
      row.notesSaved = false
      try {
        await adminAPI.updateUser(userId, { notes: currentNotes })
        subOriginalNotes.set(userId, currentNotes)
        row.notesSaved = true
        if (subNotesSavedTimers.has(userId)) clearTimeout(subNotesSavedTimers.get(userId))
        subNotesSavedTimers.set(userId, setTimeout(() => { row.notesSaved = false; subNotesSavedTimers.delete(userId) }, 2000))
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '保存备注失败'))
        row.user_notes = original
      } finally { row.savingNotes = false }
    }
    const debounceSaveSubNotes = (row) => {
      const userId = row.user?.id || row.user_id
      if (!userId) return
      if (!subOriginalNotes.has(userId)) subOriginalNotes.set(userId, row.user_notes || '')
      if (subNotesSaveTimers.has(userId)) clearTimeout(subNotesSaveTimers.get(userId))
      subNotesSaveTimers.set(userId, setTimeout(() => { saveSubNotes(row); subNotesSaveTimers.delete(userId) }, 1000))
    }
    const exportSubscriptions = async () => {
      try {
        const response = await adminAPI.exportSubscriptions()
        let blob = null
        if (response.data instanceof Blob) {
          blob = response.data
        } else if (response.data && typeof response.data === 'object' && response.data.data) {
          blob = response.data.data
        }
        if (blob instanceof Blob) {
          const contentDisposition = response.headers['content-disposition'] || response.headers['Content-Disposition']
          const beijingDate = dayjs().tz('Asia/Shanghai')
          let filename = `subscriptions_export_${beijingDate.format('YYYYMMDD')}.csv`
          if (contentDisposition) {
            let filenameMatch = contentDisposition.match(/filename\*=UTF-8''([^;]+)/i)
            if (filenameMatch && filenameMatch.length > 1) {
              filename = decodeURIComponent(filenameMatch[1])
            } else {
              filenameMatch = contentDisposition.match(/filename=['"]?([^'";]+)['"]?/i)
              if (filenameMatch && filenameMatch.length > 1) {
                filename = decodeURIComponent(filenameMatch[1])
              }
            }
          }
          const url = window.URL.createObjectURL(blob)
          const link = document.createElement('a')
          link.style.display = 'none'
          link.href = url
          link.download = filename
          document.body.appendChild(link)
          requestAnimationFrame(() => {
            link.click()
            setTimeout(() => {
              document.body.removeChild(link)
              window.URL.revokeObjectURL(url)
              }, 1000)
          })
          ElMessage.success('订阅数据导出成功，文件下载已开始')
        } else {
          ElMessage.error('导出失败：响应格式不正确，收到的是：' + (typeof response.data))
        }
      } catch (error) {
        if (error.response) {
          if (error.response.data instanceof Blob) {
            error.response.data.text().then(text => {
              try {
                const errorData = JSON.parse(text)
                ElMessage.error(errorData.message || errorData.detail || '导出失败')
              } catch (e) {
                ElMessage.error('导出失败：服务器返回错误')
              }
            }).catch(() => {
              ElMessage.error('导出失败：无法读取错误信息')
            })
          } else if (error.response.data?.message || error.response.data?.detail) {
            ElMessage.error(apiErrorMessage(error, '导出失败'))
          } else {
            ElMessage.error(`导出失败：${error.response.status} ${error.response.statusText}`)
          }
        } else if (error.message) {
          ElMessage.error(`导出失败：${error.message}`)
        } else {
          ElMessage.error('导出失败：未知错误')
        }
      }
    }
    const truncateUserAgent = truncateText // 50 正是 truncateText 的默认长度
    const formatTime = (time) => {
      return formatDateTimeSafe(time, 'YYYY-MM-DD HH:mm:ss', EMPTY_UNKNOWN)
    }
    const truncateUrl = (url) => {
      if (!url) return ''
      if (isMobile.value) {
        return url
      }
      if (url.length > 60) {
        return url.substring(0, 40) + '...' + url.substring(url.length - 15)
      }
      return url
    }
    const formatDate = formatDateTimeSafe // 默认 format/empty 一致，纯别名
    const handleSelectionChange = (selection) => {
      selectedSubscriptions.value = selection
    }
    const clearSelection = () => {
      selectedSubscriptions.value = []
    }
    const batchDeleteSubscriptions = async () => {
      if (selectedSubscriptions.value.length === 0) {
        ElMessage.warning('请先选择要删除的订阅')
        return
      }
      try {
        await confirmDelete('订阅', selectedSubscriptions.value.length, {
          title: '确认批量删除'
        })
        batchOperating.value = true
        const subscriptionIds = selectedSubscriptions.value.map(sub => sub.id)
        const response = await adminAPI.batchDeleteSubscriptions(subscriptionIds)
        if (response.data?.success !== false) {
          ElMessage.success(response.data?.message || `成功删除 ${selectedSubscriptions.value.length} 个订阅`)
          clearSelection()
          loadSubscriptions()
        } else {
          ElMessage.error(response.data?.message || '批量删除失败')
        }
      } catch (error) {
        if (error !== 'cancel') {
          ElMessage.error(apiErrorMessage(error, '批量删除失败'))
        }
      } finally {
        batchOperating.value = false
      }
    }
    const batchEnableSubscriptions = async () => {
      if (selectedSubscriptions.value.length === 0) {
        ElMessage.warning('请先选择要启用的订阅')
        return
      }
      try {
        batchOperating.value = true
        const subscriptionIds = selectedSubscriptions.value.map(sub => sub.id)
        const response = await adminAPI.batchEnableSubscriptions(subscriptionIds)
        if (response.data?.success !== false) {
          ElMessage.success(response.data?.message || `成功启用 ${selectedSubscriptions.value.length} 个订阅`)
          clearSelection()
          loadSubscriptions()
        } else {
          ElMessage.error(response.data?.message || '批量启用失败')
        }
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '批量启用失败'))
      } finally {
        batchOperating.value = false
      }
    }
    const batchDisableSubscriptions = async () => {
      if (selectedSubscriptions.value.length === 0) {
        ElMessage.warning('请先选择要禁用的订阅')
        return
      }
      try {
        await confirmWarning(`确定要禁用选中的 ${selectedSubscriptions.value.length} 个订阅吗？`, {
          title: '确认批量禁用',
          confirmButtonText: '确认禁用'
        })
        batchOperating.value = true
        const subscriptionIds = selectedSubscriptions.value.map(sub => sub.id)
        const response = await adminAPI.batchDisableSubscriptions(subscriptionIds)
        if (response.data?.success !== false) {
          ElMessage.success(response.data?.message || `成功禁用 ${selectedSubscriptions.value.length} 个订阅`)
          clearSelection()
          loadSubscriptions()
        } else {
          ElMessage.error(response.data?.message || '批量禁用失败')
        }
      } catch (error) {
        if (error !== 'cancel') {
          ElMessage.error(apiErrorMessage(error, '批量禁用失败'))
        }
      } finally {
        batchOperating.value = false
      }
    }
    const batchResetSubscriptions = async () => {
      if (selectedSubscriptions.value.length === 0) {
        ElMessage.warning('请先选择要重置的订阅')
        return
      }
      try {
        await confirmReset(`${selectedSubscriptions.value.length} 个订阅`, {
          title: '确认批量重置',
          message: `确定要重置选中的 ${selectedSubscriptions.value.length} 个订阅吗？这将生成新的订阅地址并清理所有设备。`,
          type: 'warning'
        })
        batchOperating.value = true
        const subscriptionIds = selectedSubscriptions.value.map(sub => sub.id)
        const response = await adminAPI.batchResetSubscriptions(subscriptionIds)
        if (response.data?.success !== false) {
          const data = response.data?.data || {}
          const successCount = data.success_count || selectedSubscriptions.value.length
          const failCount = data.fail_count || 0
          ElMessage.success(response.data?.message || `成功重置 ${successCount} 个订阅${failCount > 0 ? `，失败 ${failCount} 个` : ''}`)
          clearSelection()
          loadSubscriptions()
        } else {
          ElMessage.error(response.data?.message || '批量重置失败')
        }
      } catch (error) {
        if (error !== 'cancel') {
          ElMessage.error(apiErrorMessage(error, '批量重置失败'))
        }
      } finally {
        batchOperating.value = false
      }
    }
    const batchSendAdminSubEmail = async () => {
      if (selectedSubscriptions.value.length === 0) {
        ElMessage.warning('请先选择要发送邮件的订阅')
        return
      }
      try {
        batchOperating.value = true
        const subscriptionIds = selectedSubscriptions.value.map(sub => sub.id)
        const response = await adminAPI.batchSendAdminSubEmail(subscriptionIds)
        if (response.data?.success !== false) {
          const data = response.data?.data || {}
          const successCount = data.success_count || selectedSubscriptions.value.length
          const failCount = data.fail_count || 0
          ElMessage.success(response.data?.message || `成功发送 ${successCount} 封邮件${failCount > 0 ? `，失败 ${failCount} 封` : ''}`)
        } else {
          ElMessage.error(response.data?.message || '批量发送邮件失败')
        }
      } catch (error) {
        ElMessage.error(apiErrorMessage(error, '批量发送邮件失败'))
      } finally {
        batchOperating.value = false
      }
    }
    const handleSizeChange = (val) => {
      pageSize.value = val
      loadSubscriptions()
    }
    const handleCurrentChange = (val) => {
      currentPage.value = val
      loadSubscriptions()
    }
    const sortByApple = () => {
      currentSort.value = 'apple_count_desc'
      loadSubscriptions()
    }
    const sortByOnline = () => {
      currentSort.value = 'online_devices_desc'
      loadSubscriptions()
    }
    const sortByCreatedTime = () => {
      currentSort.value = 'add_time_desc'
      loadSubscriptions()
    }
    const handleSortChange = ({ column, prop, order }) => {
      if (!order) {
        currentSort.value = 'add_time_desc'
      } else {
        const direction = order === 'descending' ? 'desc' : 'asc'
        let sortField = prop
        if (prop === 'created_at') sortField = 'add_time'
        currentSort.value = `${sortField}_${direction}`
      }
      currentPage.value = 1
      loadSubscriptions()
    }
    const selectAllColumns = () => {
      visibleColumns.value = [...defaultVisibleColumns]
    }
    const clearAllColumns = () => {
      visibleColumns.value = ['qq', 'actions']
    }
    const resetToDefault = () => {
      visibleColumns.value = [...defaultVisibleColumns]
    }
    watch(visibleColumns, (newColumns) => {
      if (newColumns.length === 0) {
        visibleColumns.value = ['qq', 'actions']
        return
      }
      saveColumnSettings(newColumns)
    }, { deep: true })
    const isMobile = useMobile()
    // 从仪表盘「实时动态」/用户列表点某个用户进来时，地址里带 search=用户名 与 user_id。
    //
    // 关键：本页被 keep-alive 缓存（见 AdminLayout 的 adminKeepAlivePages），
    // onMounted **只会执行一次**。此前只在 onMounted 读参数，第二次从动态点另一个用户
    // 进来时只剩 onActivated 刷新列表、搜索词还是上一次的，看起来就是
    // 「点了 A 用户却出现 B 用户」。现在把「应用路由参数」抽出来，进入/激活/参数变化都走。
    const userFilter = ref(null) // { id, label } 精确过滤（按 user_id，不受模糊搜索影响）
    const applyRouteQuery = () => {
      const uidRaw = route.query.user_id
      const kwRaw = route.query.search
      const label = kwRaw === undefined ? '' : String(kwRaw).trim()
      let changed = false

      if (uidRaw !== undefined && String(uidRaw).trim() !== '') {
        const uid = Number(uidRaw)
        if (!Number.isNaN(uid) && uid > 0) {
          if (!userFilter.value || userFilter.value.id !== uid) {
            userFilter.value = { id: uid, label }
            // 精确过滤优先：清掉关键词，避免两个条件同时生效让人困惑
            searchForm.keyword = ''
            searchQuery.value = ''
            currentPage.value = 1
            changed = true
          }
          return changed
        }
      }

      if (label) {
        if (userFilter.value) {
          userFilter.value = null
          changed = true
        }
        if (label !== searchForm.keyword) {
          searchForm.keyword = label
          searchQuery.value = label
          currentPage.value = 1
          changed = true
        }
      }
      return changed
    }
    onMounted(() => {
      applyRouteQuery()
      loadSubscriptions()
    })

    // keep-alive 激活时：先应用本次进入带的参数，再刷新数据（避免显示缓存旧数据/旧筛选）
    onActivated(() => {
      applyRouteQuery()
      loadSubscriptions()
    })

    // 已停留在本页时参数变化（例如从别的页面再次点某个用户）也要跟随
    watch(() => [route.query.search, route.query.user_id], () => {
      if (applyRouteQuery()) loadSubscriptions()
    })
    onUnmounted(() => {
      clearSubNotesTimers()
    })
    return {
      isMobile,
      loading,
      subscriptions,
      selectedSubscriptions,
      batchOperating,
      currentPage,
      pageSize,
      total,
      searchForm,
      currentSort,
      showUserDetailDialog,
      showQRDialog,
      showColumnSettings,
      selectedUser,
      currentQRCode,
      visibleColumns,
      mobileSubscriptionFields,
      lineModeSaving,
      searchSubscriptions,
      userFilter,
      clearUserFilter,
      debouncedSearchSubscriptions,
      resetSearch,
      handleLineTypeFilter,
      getLineTypeFilterText,
      getLineTypeTagText,
      getLineTypeTagType,
      hasAssignedCustomNodes,
      updateUserLineMode,
      handleCustomNodesUpdated,
      handleSortCommand,
      updateExpireTime,
      addTime,
      updateDeviceLimit,
      addDeviceLimit,
      isExpired,
      isDeviceOverlimit,
      subUserName,
      onDeviceLimitInput,
      showQRCode,
      downloadQRCode,
      importToShadowrocket,
      showUserDetails,
      copyToClipboard,
      goToUserBackend,
      resetSubscription,
      sendSubscriptionEmail,
      toggleSubscriptionStatus,
      deleteUser,
      clearUserDevices,
      clearAllDevices,
      exportSubscriptions,
      getSubscriptionStatusType,
      getSubscriptionStatusText,
      formatDate,
      handleSelectionChange,
      clearSelection,
      batchDeleteSubscriptions,
      batchEnableSubscriptions,
      batchDisableSubscriptions,
      batchResetSubscriptions,
      batchSendAdminSubEmail,
      handleSizeChange,
      handleCurrentChange,
      selectAllColumns,
      clearAllColumns,
      resetToDefault,
      sortByApple,
      sortByOnline,
      sortByCreatedTime,
      handleSortChange,
      handleActionCommand,
      saveSubNotes,
      debounceSaveSubNotes
    }
  }
}
</script>
<style scoped lang="scss">
.header-content {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
.admin-subscriptions :deep(.el-card) {
  width: 100%;
  max-width: 100%;
}
.admin-subscriptions :deep(.list-card) {
  width: 100%;
  max-width: 100%;
}
.admin-subscriptions :deep(.search-form.list-filter-form) {
  display: grid;
  grid-template-columns: minmax(240px, 1fr) 132px 184px max-content;
  gap: 12px;
  align-items: center;
}
.admin-subscriptions :deep(.search-form.list-filter-form .el-form-item) {
  margin: 0 !important;
  min-width: 0;
}
.admin-subscriptions :deep(.search-form.list-filter-form .el-form-item:last-child) {
  justify-self: end;
  min-width: max-content;
}
.admin-subscriptions :deep(.search-form.list-filter-form .el-form-item__content) {
  display: flex;
  gap: 8px;
  width: 100%;
  min-width: 0;
}
.admin-subscriptions :deep(.search-form.list-filter-form .el-form-item:last-child .el-form-item__content) {
  width: auto;
  flex-wrap: nowrap;
}
.admin-subscriptions :deep(.search-form.list-filter-form .el-form-item:last-child .el-button) {
  flex: 0 0 auto;
  margin-left: 0;
}
.subscription-search-input,
.subscription-status-select {
  width: 100%;
  min-width: 0;
}
.mobile-toolbar-grid {
  display: grid;
  gap: 8px;
  width: 100%;
  min-width: 0;
}
.mobile-toolbar-grid--five {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}
.mobile-toolbar-dropdown {
  display: block;
  min-width: 0;
}
.mobile-toolbar-dropdown--wide {
  grid-column: span 2;
}
.mobile-toolbar-item,
.mobile-toolbar-dropdown :deep(.mobile-toolbar-item) {
  width: 100%;
  min-width: 0 !important;
  min-height: 44px;
  margin-left: 0 !important;
  padding: 6px 6px;
  border-radius: 6px;
  font-size: 12px;
  line-height: 1.25;
  white-space: normal;
  touch-action: manipulation;
}
.mobile-toolbar-item :deep(span),
.mobile-toolbar-dropdown :deep(.mobile-toolbar-item span) {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  min-width: 0;
  max-width: 100%;
  white-space: normal;
  overflow-wrap: anywhere;
  line-height: 1.25;
}
.mobile-toolbar-item :deep(.el-icon),
.mobile-toolbar-dropdown :deep(.mobile-toolbar-item .el-icon) {
  flex: 0 0 auto;
  margin-right: 0;
}
@media (max-width: 1280px) {
  .admin-subscriptions :deep(.search-form.list-filter-form) {
    grid-template-columns: minmax(220px, 1fr) 124px 168px max-content;
    gap: 10px;
  }
  .admin-subscriptions :deep(.search-form.list-filter-form .el-form-item:last-child) {
    justify-self: end;
  }
}
.admin-subscriptions-table {
  width: 100%;
}
.compact-status-tag {
  border: none;
  padding: 0 4px;
}
.deleted-user-tag {
  margin-left: 4px;
}
.sub-action-copy {
  background: #ecf5ff;
  color: #409eff;
}
.sub-action-link {
  background: #fdf6ec;
  color: #e6a23c;
}
.sub-action-success {
  background: #f0f9eb;
  color: #67c23a;
}
.sub-action-neutral {
  background: #f4f4f5;
  color: #909399;
}
.sub-action-danger {
  background: #fef0f0;
  color: #f56c6c;
}
.qq-info {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.qq-email {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 500;
  color: #303133;
  word-break: break-all;
  line-height: 1.3;
}
.special-user-tag {
  flex: 0 0 auto;
}
.line-mode-tag {
  cursor: pointer;
  user-select: none;
}
.qq-username {
  font-size: 11px;
  color: #909399;
  line-height: 1.3;
}
.detail-btn {
  width: 100%;
}
.expire-time-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px;
  border-radius: 6px;
  transition: background-color 0.2s ease, border-color 0.2s ease;
  &.expire-time-expired {
    background: #fef0f0;
    border: 1px solid #f56c6c;
  }
}
.expire-picker {
  width: 100%;
}
.quick-buttons {
  display: flex;
  gap: 4px;
  justify-content: center;
}
.quick-buttons .el-button {
  padding: 2px 6px;
  font-size: 11px;
  min-width: 0;
}
.qr-code-section {
  display: flex;
  justify-content: center;
  align-items: center;
}
/* 订阅链接列：只放复制按钮，避免长链接把表格撑宽 */
.user-filter-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0 0 10px;
}
.sub-urls-compact {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
}
.sub-urls-compact .sub-url-btn {
  padding: 0 4px;
  height: 22px;
  font-size: 12px;
}
.qr-view-btn {
  padding: 0 4px;
  height: 22px;
  font-size: 12px;
}
.qr-code {
  cursor: pointer;
  transition: opacity 0.2s ease;
}
.qr-code:hover {
  opacity: 0.82;
}
.qr-code img {
  width: 50px;
  height: 50px;
  border-radius: 4px;
}
.subscription-link {
  word-break: break-all;
}
.link-text {
  font-size: 12px;
}
.copy-link {
  cursor: pointer;
  transition: color 0.2s ease, text-decoration-color 0.2s ease;
}
.copy-link:hover {
  color: #409eff !important;
  text-decoration: underline !important;
}
.device-limit-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px;
  border-radius: 6px;
  transition: background-color 0.2s ease, border-color 0.2s ease;
  &.device-limit-overlimit {
    background: #fef0f0;
    border: 1px solid #f56c6c;
  }
}
.device-limit-input {
  width: 100%;
}
.quick-device-buttons {
  display: flex;
  gap: 4px;
  justify-content: center;
}
.quick-device-buttons .el-button {
  padding: 2px 6px;
  font-size: 11px;
  min-width: 0;
}
.quick-device-buttons-mobile {
  display: flex;
  gap: 6px;
  margin-top: 8px;
  flex-wrap: wrap;
}
.quick-device-buttons-mobile .el-button {
  flex: 1;
  min-width: 0;
  padding: 6px 8px;
  font-size: 0.75rem;
}
.action-buttons {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.button-row {
  display: flex;
  gap: 4px;
  justify-content: center;
}
.button-row .el-button {
  padding: 3px 6px;
  font-size: 11px;
  flex: 1;
  min-width: 0;
}
.user-detail-drawer {
  :deep(.el-drawer__header) {
    margin-bottom: 0;
    padding: 16px 20px;
    border-bottom: 1px solid #ebeef5;
    font-weight: 600;
    color: #303133;
  }
  :deep(.el-drawer__body) {
    padding: 20px;
    overflow-y: auto;
    @media (max-width: 768px) {
    /* 移动端搜索框触控高度 44px，占满整行 */
    .search-input,
    .el-input__wrapper {
      min-height: 44px;
    }
      padding: 12px;
    }
  }
}
.device-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
  @media (max-width: 768px) {
    flex-direction: column;
    align-items: flex-start;
    :is(h4) {
      width: 100%;
      margin-bottom: 8px;
    }
  }
}
.device-header h4 {
  margin: 0;
}
.device-stats {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  @media (max-width: 768px) {
    width: 100%;
    justify-content: space-between;
    .el-button {
      flex: 1;
      min-width: 120px;
    }
  }
}
.device-info {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}
.device-info .el-icon {
  color: #409eff;
  margin-top: 2px;
}
.device-name-details {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.device-main-name {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.device-name-text {
  font-weight: 500;
  color: #303133;
}
.device-model-info {
  display: flex;
  align-items: center;
}
.os-info {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.os-name {
  font-weight: 500;
  color: #303133;
}
.os-version {
  display: flex;
  align-items: center;
}
.empty-devices {
  text-align: center;
  padding: 20px;
}
.ip-location-cell {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
}
.detail-section {
  margin-bottom: 20px;
  @media (max-width: 768px) {
    margin-bottom: 16px;
    :deep(.el-card__body) {
      padding: 12px;
    }
    :deep(.el-card__header) {
      padding: 12px;
    }
    :deep(.el-descriptions) {
      .el-descriptions__table {
        .el-descriptions__label {
          width: 100px;
          font-size: 13px;
          padding: 8px 6px;
        }
        .el-descriptions__content {
          font-size: 13px;
          padding: 8px 6px;
        }
      }
    }
  }
  :is(h4) {
    margin: 0;
    color: #303133;
    @media (max-width: 768px) {
      font-size: 16px;
    }
  }
}
.subscription-urls {
  display: flex;
  flex-direction: column;
  gap: 16px;
  @media (max-width: 768px) {
    gap: 12px;
  }
}
.url-item {
  display: flex;
  flex-direction: column;
  gap: 8px;
  @media (max-width: 768px) {
    gap: 6px;
    :is(label) {
      font-size: 14px;
    }
    :deep(.el-input) {
      .el-input__wrapper {
        padding: 8px 12px;
      }
    }
    :deep(.el-button) {
      padding: 8px 16px;
      font-size: 14px;
    }
  }
}
.url-item :is(label) {
  font-weight: 500;
  color: #606266;
}
.device-table-wrapper {
  width: 100%;
  max-width: 100%;
  min-width: 0;
  box-sizing: border-box;
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
  @media (max-width: 768px) {
    margin: 0;
    padding: 0 12px;
    .device-table {
      min-width: 800px;
      :deep(.el-table__cell) {
        padding: 8px 4px;
        font-size: 12px;
      }
      :deep(.el-button) {
        padding: 4px 8px;
        font-size: 12px;
      }
      :deep(.el-tag) {
        font-size: 11px;
        padding: 2px 6px;
      }
    }
  }
}
.qr-dialog-content {
  text-align: center;
}
.qr-code-large img {
  width: min(250px, 100%);
  aspect-ratio: 1;
  height: auto;
  border-radius: 8px;
  margin-bottom: 16px;
}
.qr-info {
  color: #666;
}
.qr-info :is(p) {
  margin-bottom: 16px;
}
.qr-tip {
  font-size: 12px;
  color: #909399;
  margin-bottom: 16px !important;
}
@media (max-width: 768px) {
  .mobile-toolbar-grid--five {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }

  .mobile-toolbar-dropdown--wide {
    grid-column: span 2;
  }

  .qr-code img {
    width: 40px;
    height: 40px;
  }
  .subscriptions-data-view {
    :deep(.mobile-card) {
      padding: 0 !important;
      border-radius: 8px;
      overflow: hidden;
    }

    :deep(.mobile-card-body) {
      padding: 0;
    }

    .sub-card-title {
  font-weight: 600;
  font-size: 14px;
  color: var(--el-text-color-primary, #303133);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sub-card-header {
      display: flex;
      align-items: flex-start;
      gap: 10px;
      padding: 14px 16px;
      border-bottom: 1px solid #f0f0f0;
      .sub-user-info {
        display: flex;
        align-items: flex-start;
        gap: 10px;
        flex: 1;
        min-width: 0;
      }
      .el-avatar {
        flex-shrink: 0;
        margin-top: 2px;
      }
      .sub-user-meta {
        flex: 1;
        min-width: 0;
      }
      .sub-user-email {
        font-weight: 600;
        font-size: 14px;
        color: #303133;
        word-break: break-all;
        line-height: 1.4;
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: 4px;
      }
      .sub-user-id {
        font-size: 12px;
        color: #999;
        margin-top: 3px;
        display: flex;
        align-items: center;
        flex-wrap: wrap;
        gap: 2px;
      }
      .sub-goto-btn {
        flex-shrink: 0;
        align-self: center;
        border-radius: 8px;
        font-size: 12px;
        padding: 6px 14px !important;
        height: auto !important;
        min-height: 44px !important;
        touch-action: manipulation !important;
      }
    }

    .sub-section {
      padding: 12px 16px;
      border-bottom: 1px solid #f5f5f5;
      border-radius: 0;
      transition: background 0.3s;
      &.expire-time-expired {
        background: #fef0f0;
      }
      &.device-limit-overlimit {
        background: #fef0f0;
      }
      .sub-section-row {
        display: flex;
        align-items: center;
        gap: 8px;
        margin-bottom: 10px;
        /* 设备限制行：图标+标签+数值+输入框，窄屏下允许输入框换行，避免被压成一条缝 */
        flex-wrap: wrap;
      }
      .sub-section-icon {
        color: #909399;
        font-size: 16px;
        display: flex;
        align-items: center;
      }
      .sub-section-label {
        font-size: 13px;
        color: #909399;
        flex-shrink: 0;
      }
      .sub-section-value {
        margin-left: auto;
        font-size: 14px;
        font-weight: 600;
        color: #303133;
        flex-shrink: 0;
      }
      /* 设备限制行：数值紧跟标签，输入框靠右，一行显示；
         value 的 margin-left:auto 会把输入框挤到第二行，这里单独覆盖。 */
      .device-limit-row {
        gap: 6px;
        .sub-section-value {
          margin-left: 6px;
        }
      }
      /* 设备限制输入框独占下一行、接近全宽：一行内塞「标签+数值+输入框」时
         输入框只有 126px，手机上看不清数字（用户反馈）。独占一行后输入区
         宽约 190px，数字醒目、加减按钮也好点。 */
      .device-limit-row .device-limit-input-inline {
        flex: 1 0 100%;
        width: 100%;
        min-width: 100%;
        margin: 4px 0 0;
        :deep(.el-input__inner) {
          text-align: center;
          font-size: 15px;
          font-weight: 600;
        }
      }
      .device-limit-input-inline {
        /* 宽度要算上进/减两个按钮（32px * 2）：132px 时输入区约 68px，4 位数完整可见。
           注意：不要覆盖 el-input__wrapper 的左右 padding —— Element Plus 用它给
           加减按钮让位，覆盖后输入框文字会落到按钮下面，DOM 有值但人眼看不到（线上实测）。 */
        width: 132px;
        min-width: 132px;
        flex-shrink: 0;
        margin-left: auto;
        :deep(.el-input__inner) {
          font-size: 13px;
          font-weight: 600;
        }
      }
      .sub-btn-row {
        display: grid !important;
        grid-template-columns: repeat(4, 1fr) !important;
        gap: 8px;
        margin-bottom: 8px;
        .el-button {
          margin: 0 !important;
          padding: 0 4px !important;
          font-size: 12px !important;
          height: auto !important;
          min-height: 44px !important;
          border-radius: 6px !important;
          touch-action: manipulation !important;
          width: 100% !important;
        }
        &.first-btn-row {
          grid-template-columns: 1.5fr 1fr !important;
        }
        &.second-btn-row {
          grid-template-columns: repeat(4, 1fr) !important;
        }
      }
      .sub-date-picker-row {
        width: 100%;
        :deep(.el-date-editor) {
          width: 100% !important;
          min-height: 44px !important;
          .el-input__wrapper {
            padding: 0 8px !important;
          }
          .el-input__inner {
            font-size: 12px !important;
            min-height: 44px !important;
            touch-action: manipulation;
          }
        }
      }
    }

    .sub-action-grid {
      display: grid;
      grid-template-columns: repeat(4, 1fr);
      gap: 0;
      padding: 12px 8px;
      border-bottom: 1px solid #f5f5f5;
      &:last-child {
        border-bottom: none;
      }
      .sub-action-item {
        appearance: none;
        border: 0;
        background: transparent;
        font: inherit;
        color: inherit;
        display: flex;
        flex-direction: column;
        align-items: center;
        gap: 6px;
        padding: 8px 4px;
        cursor: pointer;
        border-radius: 8px;
        transition: background 0.2s;
        &:active {
          background: #f5f7fa;
        }
        &:disabled {
          cursor: not-allowed;
          opacity: 0.48;
        }
        &:focus-visible {
          outline: 2px solid var(--el-color-primary);
          outline-offset: 2px;
        }
        .sub-action-icon {
          width: 44px;
          height: 44px;
          border-radius: 8px;
          display: flex;
          align-items: center;
          justify-content: center;
          font-size: 20px;
          transition: transform 0.2s;
        }
        .sub-action-text {
          font-size: 11px;
          color: #606266;
          text-align: center;
          line-height: 1.3;
        }
      }
    }
  }
  :deep(.mobile-subscription-date-picker-popper) {
    @media (max-width: 768px) {
      position: fixed !important;
      top: auto !important;
      bottom: 0 !important;
      left: 0 !important;
      right: 0 !important;
      width: 100% !important;
      max-width: 100% !important;
      border-radius: 8px 8px 0 0 !important;
      border: 1px solid var(--el-border-color-lighter, #ebeef5) !important;
      .el-picker__popper {
        width: 100% !important;
        max-width: 100% !important;
      }
      .el-date-picker {
        width: 100% !important;
        max-width: 100% !important;
        .el-picker-panel {
          width: 100% !important;
          max-width: 100% !important;
        }
      }
    }
  }
}
.device-card {
  border: 1px solid #e4e7ed;
  border-radius: 8px;
  padding: 16px;
  background-color: #fafafa;
}
.device-main-info {
  margin-bottom: 12px;
}
.device-header-info {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 12px;
}
.device-software {
  display: flex;
  align-items: center;
  gap: 8px;
}
.software-tag {
  font-weight: 500;
}
.software-version {
  font-size: 12px;
  color: #606266;
}
.device-details {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
  margin-bottom: 12px;
}
.device-info-row {
  display: flex;
  align-items: center;
  font-size: 13px;
}
.info-label {
  font-weight: 500;
  color: #606266;
  margin-right: 8px;
  min-width: 80px;
}
.info-value {
  color: #303133;
  font-family: monospace;
}
.device-ua-section {
  border-top: 1px solid #e4e7ed;
  padding-top: 12px;
}
.ua-label {
  font-size: 12px;
  font-weight: 500;
  color: #606266;
  margin-bottom: 4px;
}
.ua-content {
  font-size: 11px;
  color: #909399;
  font-family: monospace;
  background-color: #f5f7fa;
  padding: 8px;
  border-radius: 4px;
  word-break: break-all;
  line-height: 1.4;
  max-height: 60px;
  overflow-y: auto;
}
.device-actions {
  display: flex;
  gap: 8px;
  justify-content: flex-end;
}
.sub-urls-stacked {
  display: flex;
  flex-direction: column;
  gap: 6px;
  .sub-url-row {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }
  .sub-url-label {
    font-size: 11px;
    color: #909399;
    flex-shrink: 0;
    min-width: 32px;
  }
  .link-text {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
}
.sub-count-stacked {
  display: flex;
  flex-direction: column;
  gap: 4px;
  .sub-count-row {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
  }
  .sub-count-label {
    font-size: 11px;
    color: #909399;
    min-width: 30px;
    text-align: right;
  }
}
.notes-input-wrapper {
  position: relative;
  .notes-input {
    :deep(.el-textarea__inner) {
      font-size: 12px;
      line-height: 1.4;
      padding: 6px 8px;
      resize: none;
    }
  }
  .saving-indicator, .saved-indicator {
    display: flex;
    align-items: center;
    gap: 4px;
    font-size: 11px;
    margin-top: 2px;
    color: #909399;
  }
  .saved-indicator {
    color: #67c23a;
  }
}
:deep(.notes-column) {
  background-color: var(--el-fill-color-lighter, #fafafa) !important;
}
:deep(.notes-column .cell) {
  padding: 8px !important;
  background-color: var(--el-fill-color-lighter, #fafafa) !important;
}
.column-settings {
  .settings-header {
    margin-bottom: 20px;
    :is(p) {
      margin: 0 0 15px 0;
      color: #606266;
      font-size: 14px;
    }
    .quick-actions {
      display: flex;
      gap: 10px;
      flex-wrap: wrap;
    }
  }
  .column-checkboxes {
    .checkbox-row {
      display: flex;
      flex-wrap: wrap;
      gap: 20px;
      margin-bottom: 15px;
      .el-checkbox {
        min-width: 120px;
        margin-right: 0;
      }
    }
  }
  .settings-footer {
    margin-top: 20px;
    padding-top: 15px;
    border-top: 1px solid #ebeef5;
    .tip {
      display: flex;
      align-items: flex-start;
      gap: 6px;
      margin: 0;
      color: #909399;
      font-size: 12px;
      line-height: 1.5;
      .el-icon {
        flex-shrink: 0;
        margin-top: 2px;
      }
    }
  }
}
@media (max-width: 768px) {
  .column-settings {
    .column-checkboxes .checkbox-row {
      flex-direction: column;
      gap: 10px;
      .el-checkbox {
        min-width: auto;
      }
    }
    .settings-header .quick-actions {
      flex-direction: column;
    }
  }
}
.subscription-qrcode-section {
  margin-top: 16px;
  margin-bottom: 16px;
  padding-top: 16px;
  border-top: 2px solid rgba(66, 165, 245, 0.3);
}
.qrcode-card {
  background: #f8fbff;
  border: 1px solid rgba(66, 165, 245, 0.25);
  border-radius: 8px;
  padding: 20px;
  transition: border-color 0.2s ease, background-color 0.2s ease;
  .qrcode-header {
    display: flex;
    align-items: center;
    justify-content: center;
    margin-bottom: 20px;
    font-weight: 600;
    font-size: 1rem;
    color: #1e293b;
    .qrcode-title {
      font-size: 1.05rem;
      color: #409eff;
    }
  }
  .qrcode-content {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 16px;
    .qrcode-wrapper {
      display: flex;
      justify-content: center;
      align-items: center;
      width: 100%;
      padding: 20px;
      background: #ffffff;
      border-radius: 8px;
      border: 1px solid var(--el-border-color-lighter, #ebeef5);
      .qrcode-image {
        width: 100%;
        max-width: 320px;
        min-width: 250px;
        height: auto;
        border-radius: 8px;
        display: block;
        margin: 0 auto;
      }
    }
    .qrcode-info {
      width: 100%;
      text-align: center;
      .expiry-info {
        display: flex;
        align-items: center;
        justify-content: center;
        gap: 6px;
        padding: 12px;
        background: rgba(245, 108, 108, 0.1);
        border-radius: 8px;
        border: 1px solid rgba(245, 108, 108, 0.2);
        .expiry-label {
          font-size: 0.9rem;
          color: #606266;
          font-weight: 500;
        }
        .expiry-date {
          font-size: 0.95rem;
          color: #f56c6c;
          font-weight: 600;
        }
      }
    }
    .qrcode-actions {
      display: flex;
      flex-direction: column;
      align-items: stretch;
      gap: 12px;
      width: 100%;
      .import-btn,
      .view-btn {
        width: 100%;
        min-width: 100%;
        max-width: 100%;
        height: 48px;
        min-height: 48px;
        max-height: 48px;
        font-size: 1rem;
        font-weight: 600;
        border-radius: 10px;
        transition: background-color 0.2s ease, border-color 0.2s ease, color 0.2s ease;
        display: flex;
        align-items: center;
        justify-content: center;
        margin: 0;
        padding: 0;
        box-sizing: border-box;
        :deep(.el-icon) {
          margin-right: 6px;
          flex-shrink: 0;
        }
        :deep(span) {
          display: flex;
          align-items: center;
          justify-content: center;
          width: 100%;
        }
      }
      .import-btn {
        background: #409eff;
        border: none;
        color: #ffffff;
        &:hover {
          background: #66b1ff;
        }
      }
      .view-btn {
        background: #ffffff;
        border: 1px solid #dcdfe6;
        color: #606266;
        &:hover {
          background: #f5f7fa;
          border-color: #c0c4cc;
          color: #409eff;
        }
      }
    }
  }
}
.subscription-urls-section {
  margin-top: 16px;
  margin-bottom: 16px;
  padding-top: 16px;
  border-top: 2px solid rgba(224, 231, 255, 0.6);
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.subscription-url-card {
  background: #fbfdff;
  border: 1px solid rgba(66, 165, 245, 0.2);
  border-radius: 10px;
  padding: 12px;
  transition: border-color 0.2s ease, background-color 0.2s ease;
  .url-header {
    display: flex;
    align-items: center;
    margin-bottom: 10px;
    font-weight: 600;
    font-size: 0.9rem;
    color: #1e293b;
    .url-type {
      font-size: 0.95rem;
    }
  }
  .url-content {
    display: flex;
    flex-direction: column;
    gap: 10px;
    .url-text {
      background: rgba(255, 255, 255, 0.8);
      border: 1px solid rgba(66, 165, 245, 0.15);
      border-radius: 6px;
      padding: 10px 12px;
      font-size: 0.85rem;
      color: #1e293b;
      word-break: break-all;
      line-height: 1.6;
      font-family: 'Courier New', monospace;
      min-height: 44px;
      display: flex;
      align-items: flex-start;
      white-space: pre-wrap;
      overflow-wrap: break-word;
      max-height: 120px;
      overflow-y: auto;
    }
    .copy-url-btn {
      width: 100%;
      min-height: 44px;
      font-size: 0.9rem;
      font-weight: 600;
      border-radius: 8px;
      transition: background-color 0.2s ease, border-color 0.2s ease, color 0.2s ease;
      :deep(.el-icon) {
        margin-right: 6px;
        font-size: 16px;
      }
    }
  }
  &:has(.url-header .el-icon[style*="f56c6c"]) {
    background: #fff7ed;
    border-color: rgba(245, 108, 108, 0.2);
    .url-content .url-text {
      border-color: rgba(245, 108, 108, 0.15);
    }
  }
}
@media (max-width: 768px) {
  .subscription-urls-section {
    margin-top: 12px;
    margin-bottom: 12px;
    padding-top: 12px;
    gap: 10px;
  }
  .subscription-url-card {
    padding: 10px;
    .url-header {
      margin-bottom: 8px;
      font-size: 0.85rem;
    }
    .url-content {
      gap: 8px;
      .url-text {
        padding: 8px 10px;
        font-size: 0.8rem;
        min-height: 44px;
      }
      .copy-url-btn {
        min-height: 44px;
        font-size: 0.85rem;
        touch-action: manipulation;
      }
    }
  }
}
</style>
