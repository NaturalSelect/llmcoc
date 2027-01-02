import type { OocMessage, RoomMessage } from './roomState'

export type TimelineEntry =
  | { source: 'game'; key: string; message: RoomMessage }
  | { source: 'ooc'; key: string; message: OocMessage }

function timestamp(value: unknown): number {
  const time = typeof value === 'string' ? Date.parse(value) : NaN
  return Number.isFinite(time) ? time : Infinity
}

export function buildTimeline(game: readonly RoomMessage[], ooc: readonly OocMessage[]): TimelineEntry[] {
  const tableTalk = ooc.map((message) => ({ message, time: timestamp(message.created_at) }))
  tableTalk.sort((a, b) => a.time - b.time || a.message.id - b.message.id)
  const timeline: TimelineEntry[] = []
  let nextTalk = 0
  function appendTalk() {
    const { message } = tableTalk[nextTalk++]
    timeline.push({ source: 'ooc', key: `ooc:${message.id}`, message })
  }
  // NOTE: 游戏消息保持原有的 ID 顺序，创建时间只决定桌边消息插在哪里。
  for (const message of game) {
    const time = timestamp(message.created_at)
    while (Number.isFinite(time) && nextTalk < tableTalk.length && tableTalk[nextTalk].time < time) appendTalk()
    timeline.push({ source: 'game', key: `game:${message.id}`, message })
  }
  while (nextTalk < tableTalk.length) appendTalk()
  return timeline
}
