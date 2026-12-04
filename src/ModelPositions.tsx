import type { ReactNode } from "react";
export interface PositionChannel {
  provider: string;
  model: string;
}
export type ModelRouteOrders = Record<string, string[]>;
export function positionChannels(channels: PositionChannel[], assigned?: ModelRouteOrders | null): PositionChannel[] {
  if (!assigned) return channels;
  return [
    ...channels.filter(row => !Object.hasOwn(assigned, row.model)),
    ...Object.entries(assigned).flatMap(([model, providers]) => providers.map(provider => ({ model, provider }))),
  ];
}
export function providerModelPositions(channels: PositionChannel[], provider: string) {
  const positions: Record<string, number> = Object.create(null);
  const seen = new Map<string, Set<string>>();
  for (const row of channels) {
    const peers = seen.get(row.model) ?? new Set<string>();
    peers.add(row.provider);
    seen.set(row.model, peers);
    if (row.provider === provider && !Object.hasOwn(positions, row.model)) positions[row.model] = peers.size;
  }
  return positions;
}
export function modelPositionLimit(
  model: string,
  channels: PositionChannel[],
  provider?: string,
) {
  return (
    new Set(
      channels
        .filter((c) => c.model === model && c.provider !== provider)
        .map((c) => c.provider),
    ).size + 1
  );
}
export function selectedModelPositions(
  models: string[],
  overrides: Record<string, number>,
  fallback: number,
) {
  return Object.fromEntries(
    models.map((model) => [model, overrides[model] ?? fallback]),
  );
}
export function ModelPositions({
  models,
  channels,
  provider,
  positions,
  defaultPosition,
  onChange,
  disabled,
  uniform = false,
  actions,
}: {
  models: string[];
  channels: PositionChannel[];
  provider?: string;
  positions: Record<string, number>;
  defaultPosition: number;
  onChange: (positions: Record<string, number>) => void;
  disabled?: boolean;
  uniform?: boolean;
  actions?: ReactNode;
}) {
  return (
    <section className="model-positions">
      <div className="model-alias-heading">
        <h4>各模型路由位置</h4>
        {actions}
      </div>
      {uniform && <p className="muted">当前使用统一位置。切换到“逐模型微调”即可单独调整。</p>}
      <div className="model-position-list">
        {models.map((model) => {
          const max = modelPositionLimit(model, channels, provider),
            value = positions[model] ?? defaultPosition;
          return (
            <label key={model}>
              <span>{model}</span>
              <select
                aria-label={`${model} 的路由位置`}
                value={value}
                disabled={disabled}
                onChange={(e) =>
                  onChange({ ...positions, [model]: Number(e.target.value) })
                }
              >
                {value > max && (
                  <option value={value} disabled>
                    第 {value} 位（已失效，请重选）
                  </option>
                )}
                {Array.from({ length: max }, (_, i) => (
                  <option key={i} value={i + 1}>
                    第 {i + 1} 位
                  </option>
                ))}
              </select>
            </label>
          );
        })}
      </div>
    </section>
  );
}
