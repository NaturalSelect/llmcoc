<script setup lang="ts">
import { computed, watch } from 'vue'
import { Coins, Gavel, LayoutDashboard, LogOut, ShieldCheck, ShoppingBag, Swords } from '@lucide/vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useCharactersStore } from '@/stores/characters'
import ConfirmHost from '@/components/base/ConfirmHost.vue'
import ToastHost from '@/components/base/ToastHost.vue'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const chars = useCharactersStore()

const showShell = computed(() => !route.meta.public)
const fullHeight = computed(() => !!route.meta.fullHeight)
const inSessionCount = computed(() => chars.characters.filter((c) => c.in_session).length)

const links = computed(() => {
  const base = [
    { to: '/', label: '首页', icon: LayoutDashboard, active: route.name === 'dashboard' },
    { to: '/sessions', label: '跑团大厅', icon: Swords, active: route.name === 'sessions' || route.name === 'game' },
    { to: '/shop', label: '商城', icon: ShoppingBag, active: route.name === 'shop' },
    { to: '/auction', label: '拍卖行', icon: Gavel, active: route.name === 'auction' },
  ]
  return auth.isAdmin ? [...base, { to: '/admin', label: '管理', icon: ShieldCheck, active: route.name === 'admin' }] : base
})

// NOTE: 顶栏的人物卡计数读 store，而各页面只在自己需要时才加载；刷新后直达游戏页或后台时 store 为空，会显示 0
watch(
  () => auth.user?.id,
  (id) => {
    if (id) chars.loadCharacters().catch(() => {})
  },
  { immediate: true },
)

async function logout() {
  auth.logout()
  chars.reset()
  await router.replace({ name: 'login' })
}
</script>

<template>
  <div v-if="showShell" class="night-sky flex h-dvh flex-col overflow-hidden text-fg">
    <nav
      class="z-40 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-line bg-surface/95 px-3 py-2 shadow-panel sm:px-4 lg:h-14 lg:flex-nowrap"
      :class="route.name === 'game' ? 'hidden lg:flex' : 'flex'"
    >
      <RouterLink to="/" class="flex min-w-0 items-center gap-2 font-display font-bold tracking-wider text-accent-strong sm:text-lg lg:mr-1">
        <img src="/icon.svg" alt="" class="size-8 shrink-0" />
        <span class="truncate">LLM-COC</span>
      </RouterLink>
      <div class="nav-scroll order-last flex min-w-0 basis-full items-center gap-1 lg:order-none lg:flex-1">
        <RouterLink
          v-for="l in links"
          :key="l.to"
          :to="l.to"
          :data-active="l.active ? 'true' : undefined"
          class="flex h-11 flex-1 flex-col items-center justify-center gap-1 rounded-lg text-xs whitespace-nowrap transition sm:h-9 sm:flex-row sm:gap-1.5 sm:text-sm lg:flex-none lg:px-3"
          :class="l.active ? 'bg-accent/12 font-medium text-accent-strong ring-1 ring-accent/25 ring-inset' : 'text-fg-muted hover:bg-surface-2 hover:text-fg'"
        >
          <component :is="l.icon" :size="16" :stroke-width="1.75" />
          {{ l.label }}
        </RouterLink>
      </div>
      <div class="flex shrink-0 items-center gap-2 text-sm sm:gap-3">
        <span class="flex items-center gap-1.5 whitespace-nowrap rounded-full border border-accent/20 bg-accent/5 px-2.5 py-1 text-fg-muted">
          <Coins :size="14" :stroke-width="1.75" class="text-accent" />
          <b class="font-semibold tabular-nums text-accent">{{ auth.user?.coins ?? 0 }}</b>
        </span>
        <span class="hidden whitespace-nowrap text-fg-muted sm:inline" title="现有人物卡 / 卡槽上限，阵亡的人物卡不计入；游戏中的人物卡仍占用卡槽">
          人物卡 <b class="font-medium tabular-nums text-fg">{{ chars.characters.length }}</b>/{{ auth.user?.card_slots ?? 3 }}
          <template v-if="inSessionCount > 0">（{{ inSessionCount }} 张游戏中）</template>
        </span>
        <span class="hidden max-w-28 truncate text-fg md:inline" :title="auth.user?.username">{{ auth.user?.username }}</span>
        <button
          type="button"
          class="flex h-8 items-center gap-1.5 rounded-lg px-2.5 text-fg-muted transition hover:bg-surface-2 hover:text-fg"
          @click="logout"
        >
          <LogOut :size="15" :stroke-width="1.75" />退出
        </button>
      </div>
    </nav>
    <main class="min-h-0 flex-1" :class="fullHeight ? 'flex flex-col overflow-hidden' : 'overflow-y-auto'">
      <RouterView />
    </main>
  </div>
  <RouterView v-else />
  <ToastHost />
  <ConfirmHost />
</template>

<style scoped>
.nav-scroll {
  overflow-x: auto;
  scrollbar-width: none;
}
.nav-scroll::-webkit-scrollbar {
  display: none;
}
</style>
