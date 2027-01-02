import { describe, expect, test } from 'vitest'
import type { OocMessage, RoomMessage } from './roomState'
import { buildTimeline } from './timeline'

function talk(id: number, created_at?: string): OocMessage {
  return { id, session_id: 7, user_id: 2, username: 'alice', content: `桌边${id}`, created_at }
}

describe('buildTimeline', () => {
  test('同一 id 的游戏与桌边消息保留各自的来源、键和原对象', () => {
    const game: RoomMessage = { id: 4, kind: 'player', created_at: '2026-11-28T10:00:00Z' }
    const ooc = talk(4, '2026-11-28T18:00:00+08:00')
    const entries = buildTimeline([game], [ooc])
    expect(entries).toEqual([
      { source: 'game', key: 'game:4', message: game },
      { source: 'ooc', key: 'ooc:4', message: ooc },
    ])
    expect(entries[0].message).toBe(game)
    expect(entries[1].message).toBe(ooc)
  })

  test('按时间穿插桌边消息，同刻游戏在前、桌边按 id 排序，无时间的排最后，不改输入', () => {
    const start = '2026-11-28T10:00:00Z'
    const game = [{ id: 8, created_at: start }, { id: 3, created_at: start }, { id: 9, created_at: '2026-11-28T10:01:00Z' }]
    const ooc = Object.freeze([
      talk(1),
      talk(2, '2026-11-28T10:00:30Z'),
      talk(5, start),
      talk(4, start),
      talk(6, '2026-11-28T09:59:00Z'),
      talk(3, '2026-11-28T10:02:00Z'),
    ])
    expect(buildTimeline(game, ooc).map((e) => e.key)).toEqual([
      'ooc:6', 'game:8', 'game:3', 'ooc:4', 'ooc:5', 'ooc:2', 'game:9', 'ooc:3', 'ooc:1',
    ])
  })

  test('游戏时间回退也不重排游戏消息；没有游戏消息时仍可显示桌边讨论', () => {
    const game = [{ id: 2, created_at: '2026-11-28T10:01:00Z' }, { id: 1, created_at: '2026-11-28T10:00:00Z' }]
    expect(buildTimeline(game, []).map((e) => e.key)).toEqual(['game:2', 'game:1'])
    expect(buildTimeline([], [talk(1), talk(2, '2026-11-28T10:00:00Z')]).map((e) => e.key)).toEqual(['ooc:2', 'ooc:1'])
  })
})
