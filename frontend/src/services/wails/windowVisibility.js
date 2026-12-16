import { isWailsEnvironment } from './connection.js';

// WebView2 can keep document.visibilityState === 'visible' while the native
// window is in the tray. Only resume when all three signals allow it.
export const windowVisibility = new EventTarget();
windowVisibility.hidden = Boolean(globalThis.document?.hidden);

export function watchWindowVisibility() {
  let hidden = false;
  let minimised = false;
  let disposed = false;
  const subscriptions = [];
  const update = () => {
    const next = document.hidden || hidden || minimised;
    if (next === windowVisibility.hidden) return;
    windowVisibility.hidden = next;
    windowVisibility.dispatchEvent(new Event('visibilitychange'));
  };

  document.addEventListener('visibilitychange', update);
  update();
  if (isWailsEnvironment()) {
    import('@wailsio/runtime').then(({ Events }) => {
      if (disposed) return;
      const types = Events.Types.Common;
      subscriptions.push(
        Events.On(types.WindowHide, () => { hidden = true; update(); }),
        Events.On(types.WindowShow, () => { hidden = false; update(); }),
        Events.On(types.WindowMinimise, () => { minimised = true; update(); }),
        Events.On(types.WindowUnMinimise, () => { minimised = false; update(); }),
      );
    }).catch(() => { /* Browser previews still use document visibility. */ });
  }

  return () => {
    disposed = true;
    document.removeEventListener('visibilitychange', update);
    subscriptions.forEach(unsubscribe => unsubscribe());
  };
}

export function startVisibleInterval(callback, delay, { immediate = false } = {}) {
  if (delay <= 0) return;
  let timer;
  const sync = () => {
    clearInterval(timer);
    if (windowVisibility.hidden) return;
    timer = setInterval(callback, delay);
    callback();
  };
  windowVisibility.addEventListener('visibilitychange', sync);
  if (immediate) sync();
  else if (!windowVisibility.hidden) timer = setInterval(callback, delay);
  return () => {
    clearInterval(timer);
    windowVisibility.removeEventListener('visibilitychange', sync);
  };
}
