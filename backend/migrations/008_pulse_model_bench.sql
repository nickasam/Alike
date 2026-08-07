-- 008_pulse_model_bench.sql — 最近发生 · 模型跑分 专题
-- 复用 pulse_topics / pulse_items 表结构，只加一条种子；不改表结构。
-- 见 docs/plans/pulse-model-bench-plan.md。

INSERT INTO pulse_topics (
  slug, name, emoji, description, collector_kind, collector_config,
  sort_order, refresh_interval_min
) VALUES (
  'model-bench',                          -- URL slug
  '模型跑分',                             -- Tab 名称
  '🧪',                                   -- Tab 图标
  '主流大模型公开 Benchmark 最新分数',    -- 副标题
  'livebench',                            -- 对应 collector.LiveBench.Kind()
  '{"lookback_days":90}'::jsonb,          -- limit 省略 = 全量（跟 livebench.ai 官网一致）
  3,      -- 排在 GitHub(1) / AI 大事(2) 之后
  360     -- 6 小时轮询一次；LiveBench 本身低频，多试几次抓最新快照
) ON CONFLICT (slug) DO NOTHING;
