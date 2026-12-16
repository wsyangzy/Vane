import { useSyncExternalStore } from 'react';
import { createRequestClock } from '../utils/requestLatency.js';
import { windowVisibility } from '@/services/wails/windowVisibility.js';

const clock = createRequestClock(windowVisibility);
const idleSnapshot = () => 0;
const idleSubscribe = () => () => {};

export function useRequestClock(active) {
  return useSyncExternalStore(
    active ? clock.subscribe : idleSubscribe,
    active ? clock.getSnapshot : idleSnapshot,
    idleSnapshot,
  );
}
