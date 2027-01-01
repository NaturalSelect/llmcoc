<script setup lang="ts">
import { Sparkle } from '@lucide/vue'
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import PaperCard from '@/components/base/PaperCard.vue'
import { safeRedirect } from '@/router'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()

const tab = ref<'login' | 'register'>('login')
const loading = ref(false)
const error = ref('')
const loginForm = reactive({ username: '', password: '' })
const regForm = reactive({ username: '', email: '', password: '', invite_code: '' })

async function submit() {
  loading.value = true
  error.value = ''
  try {
    if (tab.value === 'login') await auth.login(loginForm.username, loginForm.password)
    else await auth.register({ ...regForm })
    await router.replace(safeRedirect(route.query.redirect))
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

auth.loadPublicSettings()
</script>

<template>
  <div class="night-sky welcome flex min-h-dvh items-center justify-center px-4 pt-24 pb-16 sm:pb-10">
    <PaperCard padding="none" class="welcome-card w-full max-w-sm px-6 pb-8 sm:px-8">
      <header class="relative mb-6 text-center">
        <div class="-mt-16 mb-4 flex items-center justify-center gap-4 text-accent-strong">
          <Sparkle :size="17" fill="currentColor" aria-hidden="true" />
          <div class="grid size-32 place-items-center rounded-full border border-accent bg-surface ring-4 ring-accent/15">
            <img src="/icon.svg" alt="" class="size-20" />
          </div>
          <Sparkle :size="17" fill="currentColor" aria-hidden="true" />
        </div>
        <h1 class="font-display text-3xl font-bold tracking-widest text-accent-strong">LLM-COC</h1>
        <p class="mt-2 text-sm tracking-wide text-fg-muted">克苏鲁神话 TRPG · AI 主持系统</p>
      </header>

      <div class="mb-5 grid grid-cols-2 gap-1 rounded-xl bg-bg/75 p-1" role="tablist">
        <button
          v-for="t in [{ key: 'login', label: '登 录' }, { key: 'register', label: '注 册' }] as const"
          :key="t.key"
          type="button"
          role="tab"
          :aria-selected="tab === t.key"
          class="rounded-lg py-2 text-sm font-medium transition"
          :class="tab === t.key ? 'bg-surface-3 text-accent-strong' : 'text-fg-muted hover:text-fg'"
          @click="((tab = t.key), (error = ''))"
        >
          {{ t.label }}
        </button>
      </div>

      <form class="space-y-3" @submit.prevent="submit">
        <template v-if="tab === 'login'">
          <BaseInput v-model="loginForm.username" placeholder="用户名" autocomplete="username" />
          <BaseInput v-model="loginForm.password" type="password" placeholder="密码" autocomplete="current-password" />
        </template>
        <template v-else>
          <BaseInput v-model="regForm.username" placeholder="用户名（3-50字符）" autocomplete="username" />
          <BaseInput v-model="regForm.email" type="email" placeholder="邮箱" autocomplete="email" />
          <BaseInput v-model="regForm.password" type="password" placeholder="密码（至少6位）" autocomplete="new-password" />
          <BaseInput v-if="auth.publicSettings.requireInviteCode" v-model="regForm.invite_code" placeholder="邀请码" />
        </template>
        <BaseButton type="submit" class="mt-2 w-full tracking-wide" :loading="loading">
          {{ loading ? (tab === 'login' ? '验证中…' : '注册中…') : tab === 'login' ? '进入克苏鲁世界' : '创建账号' }}
        </BaseButton>
      </form>

      <p v-if="error" class="mt-3 rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-center text-sm text-danger" role="alert">
        {{ error }}
      </p>
    </PaperCard>
  </div>
</template>

<style scoped>
.welcome-card {
  border-color: color-mix(in srgb, var(--color-accent) 60%, var(--color-line));
  background-image: radial-gradient(ellipse at top, var(--color-surface-3), transparent 70%);
  box-shadow: 0 20px 80px rgb(12 5 27 / 0.6);
  outline: 1px solid color-mix(in srgb, var(--color-accent) 18%, transparent);
  outline-offset: -7px;
}
</style>
