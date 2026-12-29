## 本模组的自动进度

全队共享标记，只有成功的工具调用能解锁。以下约束优先于一般批次说明。

- 用 `query_clues` 核对线索。正式获得公开线索时用 `reveal_clue` 登记，原样带上已有的 `clue_id`。笔记、猜想或密讯不算公开发现。
- 开场和移动都用 `update_location` 逐人登记。模组场景用 `scene_id`，临时地点省略。`new_location` 只写公开地标。首访需满足 `requires_all`，重访只更新位置。
- 先登记、读回执，再发言。登记不能与 `begin_scene`、`narrate`、`whisper`、`ask_players` 或 `end_game` 同批。拒绝就没发生。只有另一个办法已经成功，才用 `override_reason` 据实说明后重试；只豁免该场景，不补标记。
- 按首次触发的 `kp_note` 主持。标记、条件、提醒和变通理由都不公开，也不写进配图。
