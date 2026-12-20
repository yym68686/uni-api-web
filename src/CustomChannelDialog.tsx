import { useEffect, useEffectEvent } from "react";
import { Check } from "./icons";

export function CustomChannelSaved({ dismiss }: { dismiss: () => void }) {
  const onDismiss = useEffectEvent(dismiss);
  useEffect(() => {
    const timer = window.setTimeout(() => onDismiss(), 3000);
    return () => window.clearTimeout(timer);
  }, []);
  return (
    <div className="route-order-toast" role="status">
      <Check size={15} aria-hidden="true" />
      渠道已保存
    </div>
  );
}
