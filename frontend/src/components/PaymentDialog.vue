<template>
  <AppDialog
    :model-value="modelValue"
    title="扫码支付"
    width="420px"
    mobile-width="92%"
    @update:model-value="onVisibleChange"
  >
    <div class="payment-dialog">
      <!-- 订单摘要 -->
      <div class="pd-summary">
        <div class="pd-amount">¥{{ amountText }}</div>
        <div class="pd-order" v-if="orderNo">订单号：{{ orderNo }}</div>
      </div>

      <!-- 支付方式提示（带图标） -->
      <div class="pd-tip">
        <PayMethodIcon :method="paymentMethod" />
        <span>{{ scanTip }}</span>
      </div>

      <!-- 二维码 -->
      <div v-if="!isPagePay" class="pd-qr">
        <img v-if="qrData" :src="qrData" alt="支付二维码" class="pd-qr-img" />
        <div v-else class="pd-qr-loading">
          <el-icon class="is-loading"><Loading /></el-icon>
          <span>正在生成二维码…</span>
        </div>
      </div>

      <!-- 易支付/页面支付：iframe -->
      <div v-else class="pd-iframe">
        <iframe :src="paymentUrl" frameborder="0" scrolling="auto" class="pd-iframe-inner"></iframe>
      </div>

      <div class="pd-status">{{ statusText }}</div>

      <!-- 手机端操作按钮 -->
      <div v-if="isMobile" class="pd-actions">
        <el-button
          v-if="!isWechat"
          type="success"
          size="large"
          class="pd-action-btn"
          @click="openAlipay"
        >
          <el-icon class="pd-btn-icon"><Wallet /></el-icon>打开支付宝App
        </el-button>
        <el-button
          v-else
          type="success"
          size="large"
          class="pd-action-btn"
          @click="openWechatTip"
        >
          <el-icon class="pd-btn-icon"><ChatDotRound /></el-icon>打开微信扫一扫
        </el-button>
      </div>
    </div>

    <template #footer>
      <div class="pd-footer">
        <el-button @click="onClose">关闭</el-button>
        <el-button type="primary" @click="$emit('check')">检查支付状态</el-button>
      </div>
    </template>
  </AppDialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { Loading, Wallet, ChatDotRound } from '@element-plus/icons-vue'
import AppDialog from '@/components/AppDialog.vue'
import PayMethodIcon from '@/components/PayMethodIcon.vue'
import {
  buildAlipayAppUrl,
  createPaymentQRCode,
  isPaymentPageUrl as isPaymentPageUrlUtil,
  qrDisplaySrc,
  isCodepayMethod,
  isWechatMethod
} from '@/utils/payment'

const props = defineProps({
  modelValue: { type: Boolean, default: false },
  paymentUrl: { type: String, default: '' },
  paymentMethod: { type: String, default: '' },
  orderNo: { type: String, default: '' },
  amount: { type: [Number, String], default: 0 },
  statusText: { type: String, default: '等待支付中…' },
  isMobile: { type: Boolean, default: false }
})

const emit = defineEmits(['update:modelValue', 'close', 'check'])

const qrData = ref('')
const amountText = computed(() => {
  const n = Number(props.amount || 0)
  return Number.isFinite(n) ? n.toFixed(2) : '0.00'
})
const isCodepay = computed(() => isCodepayMethod(props.paymentMethod))
const isWechat = computed(() => isWechatMethod(props.paymentMethod))
// 码支付一律二维码；易支付/页面支付才用 iframe
const isPagePay = computed(() => {
  if (isCodepay.value) return false
  return isPaymentPageUrlUtil(props.paymentUrl)
})
const scanTip = computed(() => (isWechat.value ? '请使用微信扫码支付' : '请使用支付宝扫码支付'))

let qrTimer = null
const buildQR = async () => {
  qrData.value = ''
  if (!props.paymentUrl || isPagePay.value) return
  try {
    qrData.value = await createPaymentQRCode(props.paymentUrl, { width: props.isMobile ? 200 : 240 })
  } catch (e) {
    // 生成失败时回退：直接把链接当二维码内容（由 qrDisplaySrc 兼容）
    qrData.value = props.paymentUrl
  }
}

watch(() => [props.modelValue, props.paymentUrl], ([visible]) => {
  if (visible) buildQR()
}, { immediate: true })

const onVisibleChange = (v) => emit('update:modelValue', v)
const onClose = () => {
  emit('update:modelValue', false)
  emit('close')
}
const openAlipay = () => {
  const appUrl = buildAlipayAppUrl(props.paymentUrl)
  window.location.href = appUrl
}
const openWechatTip = () => ElMessage.info('请打开微信「扫一扫」，扫描上方二维码完成支付')
</script>

<style scoped>
.payment-dialog { display: flex; flex-direction: column; gap: 12px; }
.pd-summary { text-align: center; }
.pd-amount { font-size: 26px; font-weight: 700; color: #f56c6c; }
.pd-order { font-size: 12px; color: #909399; margin-top: 4px; }
.pd-tip { display: flex; align-items: center; justify-content: center; gap: 6px; font-size: 14px; color: #303133; font-weight: 600; }
.pd-qr { display: flex; align-items: center; justify-content: center; padding: 12px; border: 1px solid #ebeef5; border-radius: 10px; }
.pd-qr-img { width: 200px; height: 200px; display: block; }
.pd-qr-loading { display: flex; align-items: center; gap: 8px; color: #909399; font-size: 13px; }
.pd-iframe { width: 100%; height: 340px; border: 1px solid #ebeef5; border-radius: 10px; overflow: hidden; }
.pd-iframe-inner { width: 100%; height: 100%; }
.pd-status { text-align: center; font-size: 13px; color: #909399; }
.pd-actions { display: flex; justify-content: center; }
.pd-action-btn { display: inline-flex; justify-content: center; align-items: center; min-width: 200px; margin: 0 auto; }
.pd-btn-icon { margin-right: 6px; }
.pd-footer { display: flex; justify-content: flex-end; gap: 10px; }
@media (max-width: 768px) {
  .pd-qr-img { width: 180px; height: 180px; }
  .pd-iframe { height: 45vh; }
  .pd-footer { width: 100%; }
  .pd-footer .el-button { flex: 1; }
}
</style>
