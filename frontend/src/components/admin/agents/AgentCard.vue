<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import type { AgentFormState, PingResult, ProviderConfig } from '@/api/adminTypesCore'
import { api } from '@/api/client'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import BaseSelect from '@/components/base/BaseSelect.vue'
import FormField from '@/components/base/FormField.vue'
import PaperCard from '@/components/base/PaperCard.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import { useUiStore } from '@/stores/ui'
import { errMsg } from '../shared/errMsg'
import {
  buildSavePayload,
  contextWindowPlaceholder,
  hasContextWindow,
  isPainterRole,
  pingFailureMessage,
  pingLoadingKey,
  pingSuccessMessage,
  planPing,
  responsesAvailability,
  savedMessage,
} from './agentActions'
import { agentDesc, agentLabel, isKeeperRole } from './agentRoles'

const props = defineProps<{ initial: AgentFormState; providers: ProviderConfig[] }>()
const ui = useUiStore()

// NOTE: 卡片持有自己的表单副本，不直接改 props；父组件刷新时用新 key 重建卡片，未保存的修改随之丢弃（与旧前端一致）
const form = reactive<AgentFormState>({ ...props.initial })
const saving = ref(false)
const pingingKey = ref<string | null>(null)
const responses = computed(() => responsesAvailability(form, props.providers))
const awaitingResponsesProvider = computed(() =>
  (form.responses_fast || form.responses_continuation) &&
  !props.providers.some((provider) => provider.id === form.provider_config_id),
)

function selectProvider(id: unknown) {
  if (id !== '' && typeof id !== 'number') return
  form.provider_config_id = id
  // NOTE: 只在用户切换绑定时清理；提供商列表晚于配置加载时须保留回填值。
  if (!responses.value.fast) form.responses_fast = false
  if (!responses.value.continuation) form.responses_continuation = false
}

async function save() {
  saving.value = true
  try {
    await api('PUT', '/api/admin/config/agents/' + form.role, buildSavePayload(form, props.providers))
    ui.toast(savedMessage(form.role))
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    saving.value = false
  }
}

async function ping() {
  const plan = planPing(form, props.providers)
  if (!plan.ok) {
    ui.toast(plan.error, 'error')
    return
  }
  pingingKey.value = plan.key
  try {
    const r = await api<PingResult>('POST', `/api/admin/config/providers/${plan.providerId}/ping`, plan.payload)
    ui.toast(pingSuccessMessage(plan.role, r.latency_ms, r.dimensions))
  } catch (e) {
    ui.toast(pingFailureMessage(plan.role, errMsg(e)), 'error')
  } finally {
    pingingKey.value = null
  }
}

// NOTE: 判定键含提供商：测试期间换了提供商，按钮立即恢复可点
const pinging = () => pingingKey.value === pingLoadingKey(form)
</script>

<template>
  <PaperCard tag="article" :aria-label="agentLabel(form.role)" class="space-y-4">
    <!-- NOTE: 「启用」复选框必须留在卡片底部：测试按 DOM 顺序取复选框下标（0 关温度、1 走 Chat、2 扩散模式），放到头部会打乱 -->
    <header class="flex flex-wrap items-center gap-x-3 gap-y-1">
      <h4 class="text-base font-semibold text-fg">{{ agentLabel(form.role) }}</h4>
      <span class="text-sm text-fg-subtle">{{ agentDesc(form.role) }}</span>
      <span v-if="form.model_name" class="font-mono text-xs text-fg-muted">{{ form.model_name }}</span>
      <StampBadge v-if="!form.is_active" tone="danger" class="ml-auto">已停用</StampBadge>
    </header>

    <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
      <FormField label="提供商">
        <BaseSelect :model-value="form.provider_config_id" @update:model-value="selectProvider">
          <option value="">使用全局配置</option>
          <option v-for="p in providers" :key="p.id" :value="p.id">{{ p.name }}</option>
        </BaseSelect>
      </FormField>
      <FormField label="模型名称">
        <BaseInput v-model="form.model_name" placeholder="如 gpt-4o" />
      </FormField>
      <FormField label="MaxTokens">
        <BaseInput v-model.number="form.max_tokens" type="number" />
      </FormField>
      <FormField label="Temp">
        <BaseInput v-model.number="form.temperature" type="number" step="0.1" min="0" max="2" :disabled="form.disable_temperature" />
      </FormField>
      <FormField v-if="hasContextWindow(form.role)" label="上下文窗口（token，按模型实际值填写）">
        <BaseInput
          v-model.number="form.context_window"
          type="number"
          min="0"
          :placeholder="contextWindowPlaceholder(form.role)"
        />
      </FormField>
      <FormField label="推理强度">
        <BaseSelect v-model="form.thinking_level">
          <option value="">默认（high）</option>
          <option value="none">关闭</option>
          <option value="low">低</option>
          <option value="medium">中</option>
          <option value="high">高</option>
          <option value="xhigh">极高</option>
          <option value="max">最高</option>
        </BaseSelect>
      </FormField>
      <FormField label="思考预算（token，Anthropic 专用）">
        <BaseInput
          v-model.number="form.thinking_budget_tokens"
          type="number"
          min="0"
          placeholder="0 = 自适应思考；claude-haiku-4-5 等不支持自适应的模型填 ≥1024 且小于 MaxTokens"
        />
      </FormField>
    </div>

    <div class="space-y-2 rounded-lg bg-surface-2 p-3 text-sm text-fg-muted">
      <label class="flex cursor-pointer items-start gap-2">
        <input v-model="form.disable_temperature" type="checkbox" class="mt-1 accent-accent" />
        <span>关闭 Temperature（不支持温度参数的模型，如 o1/o3）</span>
      </label>
      <template v-if="isPainterRole(form.role)">
        <label class="flex cursor-pointer items-start gap-2">
          <input v-model="form.image_via_chat" type="checkbox" class="mt-1 accent-accent" :disabled="form.diffusion_mode" />
          <span>画图走 Chat 接口（部分画图模型/中转网关只支持 /chat/completions 调用）</span>
        </label>
        <label class="flex cursor-pointer items-start gap-2">
          <input v-model="form.diffusion_mode" type="checkbox" class="mt-1 accent-accent" :disabled="form.image_via_chat" />
          <span>
            扩散模型模式（如 new-api 接入的 NovelAI：先由 Diffusion Translator 把画面描述翻译成标签式提示词（负面提示词为固定内容），再调用 /images/generations；需启用 Diffusion Translator）
          </span>
        </label>
      </template>
      <label class="flex cursor-pointer items-start gap-2">
        <input v-model="form.with_jailbreak" type="checkbox" class="mt-1 accent-accent" />
        <span>启用越狱提示词（在该 Agent 提示词外包裹破限内容，降低模型因审查拒绝创作黑暗/成人向剧情的概率）</span>
      </label>
      <label v-if="isKeeperRole(form.role)" class="flex cursor-pointer items-start gap-2">
        <input v-model="form.supports_image_input" name="supports_image_input" type="checkbox" class="mt-1 accent-accent" />
        <span>
          <span class="block text-fg">支持图片输入</span>
          <span class="block text-xs text-fg-subtle">
            仅在模型和网关支持图片输入时开启。只有本轮实际主持的守秘人（KP）能查阅私有模组图片，图片会发送给该角色的提供商。
            普通与成人向守秘人分别设置；关闭时只能参考可用文字和图片信息，不能看到图像内容。
          </span>
        </span>
      </label>
      <label v-if="form.role === 'compiler' || form.role === 'architect'" class="flex cursor-pointer items-start gap-2">
        <input v-model="form.supports_pdf_input" name="supports_pdf_input" type="checkbox" class="mt-1 accent-accent" />
        <span>
          <span class="block text-fg">支持直接读取 PDF</span>
          <span class="block text-xs text-fg-subtle">
            仅在模型和网关支持 PDF 输入时开启。直传要求 Architect 和实际提取开团信息的角色都支持 PDF。默认由 Compiler 提取，不可用时由 Architect 接手。
            管理员审核确认后，只有选为主文档的直传 PDF 会整份发送给提取模型。补充材料不随请求发送。守秘人的图片输入需另行开启。
          </span>
        </span>
      </label>
      <label v-if="responses.fast" class="flex cursor-pointer items-start gap-2">
        <input v-model="form.responses_fast" name="responses_fast" type="checkbox" class="mt-1 accent-accent" />
        <span>
          <span class="block text-fg">Responses 快速模式</span>
          <span class="block text-xs text-fg-subtle">请求 service_tier=fast；需网关支持，费用可能更高。</span>
        </span>
      </label>
      <label v-if="responses.continuation" class="flex cursor-pointer items-start gap-2">
        <input v-model="form.responses_continuation" name="responses_continuation" type="checkbox" class="mt-1 accent-accent" />
        <span>
          <span class="block text-fg">WebSocket 续接</span>
          <span class="block text-xs text-fg-subtle">
            工具轮次仅走 WebSocket（store=false），不回退 HTTP；只复用上一条已完成的响应，不支持断点恢复。
            使用原生推理设置，部分网关模型仅在 HTTP 下生效的推理强度覆盖不适用。
          </span>
        </span>
      </label>
    </div>

    <div class="flex flex-wrap items-center gap-3 border-t border-line pt-4">
      <label class="flex cursor-pointer items-center gap-2 text-sm text-fg-muted">
        <input v-model="form.is_active" type="checkbox" class="accent-accent" /> 启用
      </label>
      <BaseButton variant="ghost" size="sm" class="ml-auto" :disabled="pinging() || awaitingResponsesProvider" @click="ping">
        {{ pinging() ? '测试中…' : '测试模型' }}
      </BaseButton>
      <BaseButton size="sm" :loading="saving" :disabled="awaitingResponsesProvider" @click="save">保存配置</BaseButton>
    </div>
  </PaperCard>
</template>
