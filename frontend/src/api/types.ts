// NOTE: 只列出游戏页目前用到的字段；其余页面迁移时再按后端 handler 的 JSON 补全
import type { Scenario } from './scenarioTypes'

export interface CardStats {
  hp?: number
  san?: number
  [key: string]: unknown
}

export interface CharacterCard {
  id?: number
  name?: string
  portrait_hash?: string
  stats?: CardStats
  [key: string]: unknown
}

export interface SessionPlayer {
  user_id: number
  handout_code?: string
  location?: string
  // NOTE: role 为 'bot' 的是 AI 陪玩占的席位，判断见 game/companion.ts 的 isCompanionPlayer
  user?: { username?: string; role?: string } | null
  character_card?: CharacterCard | null
  [key: string]: unknown
}

export interface Session {
  id: number
  name?: string
  status: string
  has_password?: boolean
  created_by: number
  scenario?: Scenario | null
  players?: SessionPlayer[]
  [key: string]: unknown
}
