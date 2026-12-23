import type { AdminScenario } from '@/api/adminTypesContent'
import type { ClueRevealRule, SceneEnterRule } from '@/api/sessionTypes'
import { scenarioContent } from '@/components/scenario/scenarioFormat'

interface ScenarioRevision {
  name: string
  scenes: Array<{ id: string; name: string; description: string; triggers: string[]; on_enter?: SceneEnterRule }>
  clue_rules: (ClueRevealRule | null)[]
}

export function draftRule(rule: SceneEnterRule | ClueRevealRule = {}) {
  return {
    id: 'id' in rule ? rule.id : '',
    requires: 'requires_all' in rule ? rule.requires_all?.join('，') ?? '' : '',
    flags: rule.set_flags?.join('，') ?? '',
    note: rule.kp_note ?? '',
  }
}

export function revisionDraft(source: AdminScenario | null) {
  // NOTE: 服务端解码 content 时已排好线索顺序，不能读原始 data 或过滤掉没有规则的线索。
  const content = scenarioContent(source)
  return {
    name: source ? `${source.name}（新版）` : '',
    scenes: (content.scenes ?? []).map((scene) => ({
      id: scene.id ?? '',
      name: scene.name ?? '',
      description: scene.description ?? '',
      triggers: [...(scene.triggers ?? [])],
      rule: scene.on_enter ? draftRule(scene.on_enter) : null,
    })),
    clues: (content.clues ?? []).map((clue) => ({
      summary: clue.summary ?? '',
      source: clue.source ?? '',
      rule: clue.on_reveal ? draftRule(clue.on_reveal) : null,
    })),
  }
}

function flags(text: string): string[] {
  return text.split(/[,，]/).map((s) => s.trim()).filter(Boolean)
}

function effect(rule: ReturnType<typeof draftRule>) {
  const set_flags = flags(rule.flags)
  const kp_note = rule.note.trim()
  return { ...(set_flags.length && { set_flags }), ...(kp_note && { kp_note }) }
}

export function revisionPayload(draft: ReturnType<typeof revisionDraft>): ScenarioRevision {
  return {
    name: draft.name.trim(),
    scenes: draft.scenes.map(({ id, name, description, triggers, rule }) => {
      const scene = { id: id.trim(), name: name.trim(), description: description.trim(), triggers: triggers.map((s) => s.trim()).filter(Boolean) }
      if (!rule) return scene
      const requires_all = flags(rule.requires)
      return { ...scene, on_enter: { ...(requires_all.length && { requires_all }), ...effect(rule) } }
    }),
    clue_rules: draft.clues.map(({ rule }) => rule ? { id: rule.id.trim(), ...effect(rule) } : null),
  }
}

const validKey = /^[\p{Script=Han}a-zA-Z0-9._-]{1,64}$/u

function ruleIssue(rule: SceneEnterRule | ClueRevealRule): string | null {
  const requires = 'requires_all' in rule ? rule.requires_all ?? [] : []
  const sets = rule.set_flags ?? []
  if ('id' in rule && !validKey.test(rule.id)) return '请填写有效的规则标识'
  if (![...requires, ...sets].every((flag) => validKey.test(flag))) return '标记格式不正确'
  if ([...(rule.kp_note ?? '')].length > 1000) return 'KP 提醒不能超过 1000 字'
  if (!sets.length && !rule.kp_note && !requires.length) {
    return 'id' in rule ? '请设置标记或填写 KP 提醒' : '请填写前置标记、设置标记或 KP 提醒中的至少一项'
  }
  return null
}

interface RevisionIssue {
  message: string
  scene?: number
  clue?: number
}

export function revisionIssue({ name, scenes, clue_rules }: ScenarioRevision): RevisionIssue | null {
  if (!name) return { message: '请填写新版模组名称' }
  const reachable = new Set<string>()
  const clueIds = new Set<string>()
  for (const [i, rule] of clue_rules.entries()) {
    if (!rule) continue
    const issue = ruleIssue(rule)
    if (issue) return { clue: i, message: `线索 ${i + 1}：${issue}` }
    if (clueIds.has(rule.id)) return { clue: i, message: `线索 ${i + 1} 的规则标识重复` }
    clueIds.add(rule.id)
    rule.set_flags?.forEach((flag) => reachable.add(flag))
  }
  const sceneIds = new Set<string>()
  for (const [i, scene] of scenes.entries()) {
    if (!scene.id) return { scene: i, message: `场景 ${i + 1} 缺少 ID` }
    if (!scene.name) return { scene: i, message: `场景 ${i + 1} 缺少名称` }
    if (sceneIds.has(scene.id)) return { scene: i, message: `场景 ${i + 1} 的 ID 重复` }
    sceneIds.add(scene.id)
    const issue = scene.on_enter && ruleIssue(scene.on_enter)
    if (issue) return { scene: i, message: `场景 ${i + 1}：${issue}` }
  }

  // NOTE: 从线索和无前置场景出发，反复加入可进入场景的标记，避免自锁或循环依赖被误判为可达。
  let previousSize: number
  do {
    previousSize = reachable.size
    for (const { on_enter: rule } of scenes) {
      if (!rule || rule.requires_all?.some((flag) => !reachable.has(flag))) continue
      rule.set_flags?.forEach((flag) => reachable.add(flag))
    }
  } while (previousSize !== reachable.size)
  for (const [i, scene] of scenes.entries()) {
    const missing = scene.on_enter?.requires_all?.find((flag) => !reachable.has(flag))
    if (missing) return { scene: i, message: `场景 ${i + 1}：前置标记「${missing}」没有可达来源` }
  }
  return null
}
