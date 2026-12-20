<template>
  <div v-if="visible" class="space-y-1">
    <!--
      Unified action row. Parents that already render their own "local query"
      affordance (e.g. AccountUsageCell's active-sampling refresh) pass it in
      via the #pre-actions slot so the user sees a single row of related
      buttons rather than two near-duplicate "查询" rows.

      The 5h / 7d window bars are deliberately NOT rendered here — the local
      active-sampling display (UsageProgressBar in AccountUsageCell) already
      owns that real estate. This cell queries Codex points and reset credits,
      and lets the operator consume a reset credit if needed.
    -->
    <div class="flex flex-wrap items-center gap-1.5">
      <slot name="pre-actions" />

      <button
        type="button"
        data-testid="reset-credit-count"
        class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
        :disabled="loading || resetting"
        :title="countButtonTitle"
        @click="handleQuery()"
      >
        <svg
          class="h-2.5 w-2.5"
          :class="{ 'animate-spin': loading }"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
          />
        </svg>
        {{ t('admin.accounts.openaiQuotaReset.count') }}<span v-if="data"> {{ availableResetCount }}</span>
      </button>

      <button
        type="button"
        data-testid="reset-credit-use"
        class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-orange-600 transition-colors hover:bg-orange-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-orange-400 dark:hover:bg-orange-900/30"
        :disabled="resetting || loading || !canReset"
        :title="resetButtonTitle"
        @click="openResetConfirm"
      >
        <svg
          class="h-2.5 w-2.5"
          :class="{ 'animate-spin': resetting }"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M20 12a8 8 0 11-2.343-5.657L20 8m0 0V4m0 4h-4"
          />
        </svg>
        {{ t('admin.accounts.openaiQuotaReset.reset') }}
      </button>

      <button
        v-if="!glm"
        type="button"
        data-testid="codex-credits"
        class="inline-flex max-w-full items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 transition-colors hover:bg-emerald-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-emerald-400 dark:hover:bg-emerald-900/30"
        :disabled="loading || resetting"
        :title="creditsButtonTitle"
        @click="handleQuery()"
      >
        {{ t('admin.accounts.openaiQuotaReset.points') }}
        <span class="truncate tabular-nums">{{ creditsDisplay }}</span>
      </button>
      <OpenAIReferralCell v-if="!glm" :account="account" />
    </div>

    <div v-if="creditsCacheWarning" class="text-[10px] text-amber-600 dark:text-amber-400">
      {{ t('admin.accounts.openaiQuotaReset.pointsCachePersistFailed') }}
    </div>

    <div
      v-if="autoResetState"
      class="flex flex-wrap items-center gap-1 text-[10px]"
      data-testid="auto-reset-credit-state"
    >
      <span
        class="inline-flex items-center rounded px-1.5 py-0.5 font-medium"
        :class="autoResetStateClass"
      >
        {{ autoResetStateLabel }}
        <span v-if="autoResetState.trigger_window" class="ml-1 tabular-nums">
          {{ autoResetState.trigger_window }}
        </span>
      </span>
      <span v-if="autoResetState.checked_at" class="text-gray-500 dark:text-gray-400">
        {{ formatResetCreditExpiry(autoResetState.checked_at, 'short') }}
      </span>
      <span
        v-if="autoResetState.error_code"
        class="max-w-full truncate text-red-600 dark:text-red-400"
        :title="autoResetState.error_code"
      >
        {{ autoResetState.error_code }}
      </span>
    </div>

    <div v-if="primaryResetCreditExpiry" class="space-y-1">
      <div class="flex flex-wrap items-center gap-1">
        <span
          class="inline-flex max-w-full items-center rounded bg-gray-100 px-1.5 py-0.5 text-[10px] leading-4 text-gray-600 tabular-nums dark:bg-dark-800 dark:text-gray-300"
          :title="t('admin.accounts.openaiQuotaReset.expiresAtFull', { time: formatResetCreditExpiry(primaryResetCreditExpiry, 'full') })"
        >
          {{ t('admin.accounts.openaiQuotaReset.expiresAt', { time: formatResetCreditExpiry(primaryResetCreditExpiry, 'short') }) }}
        </span>
        <button
          v-if="hiddenResetCreditCount > 0"
          type="button"
          data-testid="reset-credit-expiry-toggle"
          class="inline-flex items-center rounded-full bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium leading-4 text-gray-600 transition-colors hover:bg-gray-200 dark:bg-dark-800 dark:text-gray-300 dark:hover:bg-dark-700"
          :aria-expanded="showResetCreditDetails"
          :aria-label="resetCreditDetailsToggleLabel"
          :title="resetCreditDetailsTitle"
          @click="toggleResetCreditDetails"
        >
          +{{ hiddenResetCreditCount }}
        </button>
      </div>

      <div
        v-if="showResetCreditDetails && resetCreditExpirations.length > 1"
        data-testid="reset-credit-expiry-details"
        class="inline-grid max-w-full gap-0.5 rounded border border-gray-200 bg-white px-1.5 py-1 text-[10px] leading-4 text-gray-600 shadow-sm dark:border-dark-700 dark:bg-dark-900 dark:text-gray-300"
      >
        <span class="sr-only">{{ t('admin.accounts.openaiQuotaReset.expirationDetails') }}</span>
        <span
          v-for="(expiresAt, index) in resetCreditExpirations"
          :key="`${expiresAt}-${index}`"
          class="flex min-w-0 items-center gap-1 tabular-nums"
          :title="t('admin.accounts.openaiQuotaReset.expiresAtFull', { time: formatResetCreditExpiry(expiresAt, 'full') })"
        >
          <span class="h-1 w-1 shrink-0 rounded-full bg-gray-400 dark:bg-dark-500" />
          <span class="truncate">{{ formatResetCreditExpiry(expiresAt, 'short') }}</span>
        </span>
      </div>
    </div>

    <!-- Error / success feedback -->
    <div
      v-if="error"
      class="text-[10px] text-red-600 dark:text-red-400"
      :title="error"
    >
      {{ truncatedError }}
    </div>
    <div
      v-else-if="resetWarning"
      class="text-[10px] text-amber-600 dark:text-amber-400"
    >
      {{ resetWarning }}
    </div>
    <div
      v-else-if="resetMessage"
      class="text-[10px] text-emerald-600 dark:text-emerald-400"
    >
      {{ resetMessage }}
    </div>

    <ConfirmDialog
      :show="showResetConfirm"
      :title="t(glm ? 'admin.accounts.openaiQuotaReset.glmConfirmTitle' : 'admin.accounts.openaiQuotaReset.confirmTitle')"
      :message="resetConfirmMessage"
      :confirm-text="t('admin.accounts.openaiQuotaReset.reset')"
      :cancel-text="t('common.cancel')"
      danger
      @confirm="confirmReset"
      @cancel="showResetConfirm = false"
    />
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account } from '@/types'
import { extractApiErrorCode, extractApiErrorMetadata } from '@/utils/apiError'
import {
  refreshOpenAIQuota,
  resetOpenAIQuota,
  type OpenAIRateLimitResetCreditDetail,
  type OpenAIRateLimitResetCredits,
  type OpenAIQuotaUsage,
  type OpenAIQuotaResetResult
} from '@/api/admin/accounts'
import { refreshGLMResetCredits, useGLMResetCredit } from '@/api/admin/cnProviders'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import OpenAIReferralCell from '@/components/account/OpenAIReferralCell.vue'

const props = defineProps<{
  account: Account
  glm?: boolean
}>()

const emit = defineEmits<{
  'account-updated': [account: Account]
  'glm-reset': []
  'account-error': [failure: { id: number; message: string }]
}>()

const { t } = useI18n()

const visible = computed(() => props.glm || (props.account.platform === 'openai' && props.account.type === 'oauth'))

const loading = ref(false)
const resetting = ref(false)
const error = ref<string | null>(null)
const data = ref<OpenAIRateLimitResetCredits | null>(null)
const cachedData = ref<OpenAIRateLimitResetCredits | null>(null)
const resetMessage = ref<string | null>(null)
const resetWarning = ref<string | null>(null)
const showResetConfirm = ref(false)
const showResetCreditDetails = ref(false)
const creditsCacheWarning = ref(false)

const readCachedCredits = (account: Account) => {
  const snapshot = account.extra?.codex_credits_snapshot
  const credits = snapshot?.credits
  if (!credits || typeof credits.has_credits !== 'boolean' || typeof credits.unlimited !== 'boolean') return null
  if (credits.balance != null && typeof credits.balance !== 'string') return null
  return { credits, fetched_at: snapshot.fetched_at }
}
const creditsData = ref(readCachedCredits(props.account))
const creditsDisplay = computed(() => {
  const credits = creditsData.value?.credits
  if (!credits) return '—'
  if (credits.unlimited) return t('admin.accounts.openaiQuotaReset.pointsUnlimited')
  if (!credits.has_credits) return '0'
  const balance = credits.balance?.trim()
  // Keep the upstream decimal string intact, including fractional points.
  if (balance && Number.isFinite(Number(balance)) && Number(balance) >= 0) return balance
  return t('admin.accounts.openaiQuotaReset.pointsAvailable')
})
const creditsButtonTitle = computed(() => {
  const fetchedAt = creditsData.value?.fetched_at
  const refresh = t('admin.accounts.openaiQuotaReset.pointsTooltip')
  if (!fetchedAt || !Number.isFinite(fetchedAt)) return refresh
  return `${refresh}\n${t('admin.accounts.openaiQuotaReset.pointsUpdatedAt', {
    time: new Date(fetchedAt * 1000).toLocaleString()
  })}`
})

const updateCredits = (usage: OpenAIQuotaUsage | null) => {
  creditsData.value = usage?.credits ? { credits: usage.credits, fetched_at: usage.fetched_at } : null
}

type AutoResetCreditState = NonNullable<NonNullable<Account['extra']>['codex_auto_reset_credit_state']>
const validAutoResetStatuses = new Set(['checking', 'available', 'resetting', 'success', 'no_credit', 'failed'])
const autoResetState = computed<AutoResetCreditState | null>(() => {
  if (props.glm || props.account.extra?.auto_reset_credit_enabled !== true) return null
  const state = props.account.extra?.codex_auto_reset_credit_state
  if (!state || typeof state !== 'object' || !validAutoResetStatuses.has(String(state.status))) return null
  return state
})
const autoResetStateLabel = computed(() => {
  if (!autoResetState.value?.status) return ''
  const keyByStatus: Record<string, string> = {
    checking: 'checking',
    available: 'available',
    resetting: 'resetting',
    success: 'success',
    no_credit: 'noCredit',
    failed: 'failed'
  }
  return t(`admin.accounts.openaiQuotaReset.autoStatus.${keyByStatus[autoResetState.value.status]}`)
})
const autoResetStateClass = computed(() => {
  switch (autoResetState.value?.status) {
    case 'available':
      return 'bg-blue-50 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300'
    case 'success':
      return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
    case 'no_credit':
    case 'failed':
      return 'bg-red-50 text-red-700 dark:bg-red-900/30 dark:text-red-300'
    case 'resetting':
      return 'bg-orange-50 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300'
    default:
      return 'bg-gray-100 text-gray-600 dark:bg-dark-800 dark:text-gray-300'
  }
})

// Rehydrate the card from the persisted snapshot. Credits that already expired
// are dropped and the count is clamped to what remains: the snapshot has no
// freshness signal, so an unfiltered read would offer to consume credits that no
// longer exist. A snapshot claiming credits with no usable expiration left is
// treated as absent, which keeps the reset button gated on a live query.
const readCachedResetCredits = (account: Account): OpenAIRateLimitResetCredits | null => {
  const cached = props.glm ? account.extra?.glm_reset_credit_snapshot : account.extra?.codex_reset_credit_snapshot
  if (!cached || typeof cached !== 'object' || Array.isArray(cached)) return null

  const { available_count: count, credits: rawCredits } = cached as {
    available_count?: unknown
    credits?: unknown
  }
  if (typeof count !== 'number' || !Number.isFinite(count)) return null

  const now = Date.now()
  const credits: OpenAIRateLimitResetCreditDetail[] = []
  if (Array.isArray(rawCredits)) {
    for (const credit of rawCredits) {
      if (!credit || typeof credit !== 'object') continue
      const { expires_at: expiresAt, record_id: recordID, reset_type: resetType, grant_type: grantType } = credit as Record<string, unknown>
      if (typeof expiresAt !== 'string' || expiresAt.trim() === '') continue
      const expiryTime = new Date(expiresAt).getTime()
      // Unparsable timestamps are kept: they are already rendered verbatim and
      // dropping them would silently understate the available count.
      if (!Number.isNaN(expiryTime) && expiryTime <= now) continue
      credits.push({
        expires_at: expiresAt,
        record_id: props.glm && typeof recordID === 'number' && Number.isSafeInteger(recordID) ? recordID : undefined,
        reset_type: props.glm && (resetType === 'WEEK' || resetType === 'FIVE_HOUR') ? resetType : undefined,
        grant_type: props.glm && typeof grantType === 'string' ? grantType : undefined
      })
    }
  }
  const availableCount = Math.min(Math.max(count, 0), credits.length)
  // A snapshot that claimed credits but has none left is no longer informative;
  // report "unknown" so the operator re-queries instead of trusting it.
  if (count > 0 && availableCount <= 0) return null
  return { available_count: availableCount, credits }
}

cachedData.value = readCachedResetCredits(props.account)
data.value = cachedData.value

// 影子账号的额度查询会 resolve 到母账号,但影子本身不支持重置(后端返回 409);
// 重置必须在母账号上进行。前端据此禁用影子的重置入口(外审 F6)。
const isShadow = computed(() => props.account.parent_account_id != null)

const availableResetCount = computed(() => data.value?.available_count ?? 0)
// Prefer the live payload and fall back to the persisted snapshot only when the
// live state is unknown, so the count and the expirations never come from two
// different generations of the same data.
const resetCreditExpirations = computed(() =>
  ((data.value ?? cachedData.value)?.credits ?? [])
    .map((credit) => credit.expires_at?.trim() ?? '')
    .filter((expiresAt) => expiresAt.length > 0)
    .sort(compareResetCreditExpiry)
)
const primaryResetCreditExpiry = computed(() => resetCreditExpirations.value[0] ?? '')
const hiddenResetCreditCount = computed(() => Math.max(resetCreditExpirations.value.length - 1, 0))
type GLMResetCard = Required<OpenAIRateLimitResetCreditDetail>
const selectedGLMCard = ref<GLMResetCard | null>(null)
let pendingGLMReset: { card: GLMResetCard; requestID: string } | null = null
const nextGLMCard = computed(() => (data.value?.credits ?? [])
  .filter((card): card is GLMResetCard => !!card.record_id && Number.isSafeInteger(card.record_id) && card.record_id > 0 &&
    (card.reset_type === 'WEEK' || card.reset_type === 'FIVE_HOUR') && !!card.grant_type && !!card.expires_at && Date.parse(card.expires_at) > Date.now())
  .sort((a, b) => Date.parse(a.expires_at) - Date.parse(b.expires_at))[0])
const canReset = computed(() => availableResetCount.value > 0 && !isShadow.value && (!props.glm || !!nextGLMCard.value))
const resetConfirmMessage = computed(() => props.glm
  ? t('admin.accounts.openaiQuotaReset.glmConfirmMessage', {
    windows: t(selectedGLMCard.value?.reset_type === 'WEEK'
      ? 'admin.accounts.openaiQuotaReset.glmWeeklyWindows'
      : 'admin.accounts.openaiQuotaReset.glmFiveHourWindow'),
    count: Math.max(availableResetCount.value - 1, 0)
  })
  : t('admin.accounts.openaiQuotaReset.confirmMessage', { count: availableResetCount.value }))

const resetCreditDetailsTitle = computed(() =>
  resetCreditExpirations.value
    .map((expiresAt) => formatResetCreditExpiry(expiresAt, 'full'))
    .join('\n')
)

const resetCreditDetailsToggleLabel = computed(() => {
  if (showResetCreditDetails.value) {
    return t('admin.accounts.openaiQuotaReset.collapseExpirations')
  }
  return t('admin.accounts.openaiQuotaReset.expandExpirations', { count: hiddenResetCreditCount.value })
})

const resetButtonTitle = computed(() => {
  if (isShadow.value) return t('admin.accounts.openaiQuotaReset.resetTooltipShadow')
  if (!data.value || (props.glm && availableResetCount.value > 0 && !nextGLMCard.value)) return t('admin.accounts.openaiQuotaReset.resetTooltipNeedQuery')
  if (!canReset.value) return t('admin.accounts.openaiQuotaReset.resetTooltipNoCredits')
  return t('admin.accounts.openaiQuotaReset.resetTooltipReady')
})

// "次数" button doubles as the upstream-query trigger and the count display.
// Tooltip differs between "click to load" (no data yet) and "click to refresh".
const countButtonTitle = computed(() => {
  if (props.glm) return t('admin.accounts.openaiQuotaReset.glmCountTooltip')
  if (!data.value) return t('admin.accounts.openaiQuotaReset.countTooltipLoad')
  return t('admin.accounts.openaiQuotaReset.countTooltipRefresh')
})

const truncatedError = computed(() => {
  if (!error.value) return ''
  return error.value.length > 80 ? `${error.value.slice(0, 80)}…` : error.value
})

const getResetCreditExpiryTime = (value: string): number => {
  const time = new Date(value).getTime()
  return Number.isNaN(time) ? Number.POSITIVE_INFINITY : time
}

const compareResetCreditExpiry = (a: string, b: string): number => {
  const diff = getResetCreditExpiryTime(a) - getResetCreditExpiryTime(b)
  if (diff !== 0) return diff
  return a.localeCompare(b)
}

const formatResetCreditExpiry = (value: string, style: 'short' | 'full'): string => {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value

  const options: Intl.DateTimeFormatOptions = {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit'
  }
  if (style === 'full') {
    options.year = 'numeric'
  }

  return new Intl.DateTimeFormat(undefined, options).format(date)
}

const extractErrorMessage = (e: unknown): string => {
  // The project's axios response interceptor (api/client.ts) flattens server
  // errors into { status, code, message, reason, ... } and re-rejects them, so
  // the message lives at the top level rather than under .response.data. Fall
  // back to the raw axios shape for the cancellation/network branches that
  // bypass the flattening, and finally to the generic i18n string.
  const err = e as {
    message?: string
    reason?: string
    response?: { data?: { message?: string; error?: string } }
  }
  return (
    err?.message ||
    err?.reason ||
    err?.response?.data?.message ||
    err?.response?.data?.error ||
    t('common.error')
  )
}

const toggleResetCreditDetails = () => {
  if (hiddenResetCreditCount.value <= 0) return
  showResetCreditDetails.value = !showResetCreditDetails.value
}

const handleQuery = async () => {
  if (loading.value || resetting.value) return
  const accountID = props.account.id
  loading.value = true
  creditsCacheWarning.value = false
  error.value = null
  resetMessage.value = null
  resetWarning.value = null
  showResetCreditDetails.value = false
  try {
    const result = props.glm ? await refreshGLMResetCredits(accountID) : await refreshOpenAIQuota(accountID)
    if (props.account.id !== accountID) return
    if ('fetched_at' in result) {
      updateCredits(result)
      creditsCacheWarning.value = result.credits_cache_persisted === false
    }
    // The upstream read succeeded even when the snapshot write was rejected, so
    // the live count is always adopted. Only the persisted view is left alone,
    // which keeps the displayed expirations consistent with what is stored.
    data.value = result.rate_limit_reset_credits ?? { available_count: 0 }
    if (result.cache_persisted) {
      cachedData.value = data.value
    } else {
      resetWarning.value = t(props.glm
        ? 'admin.accounts.openaiQuotaReset.glmCachePersistFailed'
        : 'admin.accounts.openaiQuotaReset.refreshCachePersistFailed')
    }
  } catch (e) {
    if (props.account.id !== accountID) return
    error.value = extractErrorMessage(e)
    // Only patch the credential owner after the server confirms the status write.
    const ownerID = props.account.parent_account_id ?? accountID
    if (extractApiErrorCode(e) === 'OPENAI_QUOTA_UPSTREAM_ERROR' &&
        extractApiErrorMetadata(e)?.account_error_id === String(ownerID)) {
      emit('account-error', { id: ownerID, message: error.value })
      error.value = t('admin.accounts.needsReauth')
    }
  } finally {
    if (props.account.id === accountID) loading.value = false
  }
}

const openResetConfirm = () => {
  if (resetting.value || loading.value) return
  if (!canReset.value) {
    error.value = t('admin.accounts.openaiQuotaReset.noCreditsAvailable')
    return
  }
  selectedGLMCard.value = props.glm ? nextGLMCard.value ?? null : null
  showResetConfirm.value = true
}

const newGLMResetRequestID = () => {
  if (globalThis.crypto.randomUUID) return globalThis.crypto.randomUUID()
  const bytes = globalThis.crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, n => n.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

const confirmReset = async () => {
  if (props.glm && !showResetConfirm.value) return
  showResetConfirm.value = false
  if (resetting.value) return
  if (!canReset.value) {
    error.value = t('admin.accounts.openaiQuotaReset.noCreditsAvailable')
    return
  }
  resetting.value = true
  const accountID = props.account.id
  creditsCacheWarning.value = false
  error.value = null
  resetMessage.value = null
  resetWarning.value = null
  try {
    if (props.glm) {
      const card = selectedGLMCard.value
      if (!card || Date.parse(card.expires_at) <= Date.now()) return
      if (pendingGLMReset?.card.record_id !== card.record_id || pendingGLMReset?.card.reset_type !== card.reset_type || pendingGLMReset?.card.grant_type !== card.grant_type) {
        pendingGLMReset = { card, requestID: newGLMResetRequestID() }
      }
      const result = await useGLMResetCredit(accountID, card, pendingGLMReset.requestID)
      if (props.account.id !== accountID) return
      pendingGLMReset = null
      selectedGLMCard.value = null
      data.value = result.rate_limit_reset_credits
      cachedData.value = data.value
      showResetCreditDetails.value = false
      if (!data.value) resetWarning.value = t('admin.accounts.openaiQuotaReset.glmResetRefreshFailed')
      else if (!result.cache_persisted) resetWarning.value = t('admin.accounts.openaiQuotaReset.glmResetCacheFailed')
      else resetMessage.value = t('admin.accounts.openaiQuotaReset.glmResetSuccess')
      emit('glm-reset')
      return
    }
    const result: OpenAIQuotaResetResult = await resetOpenAIQuota(accountID)
    if (props.account.id !== accountID) return
    updateCredits(result.quota ?? null)
    showResetCreditDetails.value = false
    if (result.cache_refreshed && result.quota) {
      data.value = result.quota.rate_limit_reset_credits ?? { available_count: 0 }
      cachedData.value = data.value
    } else {
      // A credit was consumed but the post-reset count could not be read back.
      // Whatever we still hold is one generation stale, so report the count as
      // unknown instead of letting a second consumption start from stale data.
      data.value = null
    }
    if (result.account) emit('account-updated', result.account)

    if (result.warning_code === 'reset_credit_cache_refresh_failed') {
      resetWarning.value = t('admin.accounts.openaiQuotaReset.resetCacheRefreshFailed')
    } else if (result.warning_code === 'account_state_recovery_failed') {
      resetWarning.value = t('admin.accounts.openaiQuotaReset.resetAccountRecoveryFailed')
    } else if (result.warning_code === 'account_state_refresh_failed') {
      resetWarning.value = t('admin.accounts.openaiQuotaReset.resetAccountRefreshFailed')
    } else {
      resetMessage.value = t('admin.accounts.openaiQuotaReset.resetSuccess', {
        windows: result.windows_reset
      })
    }
  } catch (e) {
    if (props.account.id !== accountID) return
    if (props.glm) {
      data.value = null
      cachedData.value = null
    }
    error.value = extractErrorMessage(e)
  } finally {
    if (props.account.id === accountID) resetting.value = false
  }
}

// 二开：glm 也是重置要监听的目标；用多源 watch，避免返回新数组导致每次父级刷新都清空本地 error。
watch(
  [() => props.account.id, () => props.glm],
  () => {
    // Account row may be reused across paginated lists; reset local state.
    cachedData.value = readCachedResetCredits(props.account)
    data.value = cachedData.value
    creditsData.value = readCachedCredits(props.account)
    creditsCacheWarning.value = false
    error.value = null
    resetMessage.value = null
    resetWarning.value = null
    loading.value = false
    resetting.value = false
    showResetConfirm.value = false
    selectedGLMCard.value = null
    pendingGLMReset = null
    showResetCreditDetails.value = false
  }
)

watch(
  resetCreditExpirations,
  () => {
    if (hiddenResetCreditCount.value <= 0) {
      showResetCreditDetails.value = false
    }
  }
)
</script>
