const smoothDesktopPixels = 2_300_000;

// The guest reports its running pixel density. Zoom changes its logical workspace size,
// while noVNC fits the resulting framebuffer into the available CSS area.
// A guest that follows its viewer is given pixelRatio, the density of the
// screen showing it: it renders one pixel per screen pixel, and zoom changes
// the density instead of the pixel count. The reduced-clarity setting (1.5)
// keeps three quarters of those pixels in each direction.
export function displayGeometry({ width, height }, { desktop = false, zoom = 1, density = 2, pixelRatio } = {}) {
  const minWidth = desktop ? 320 : 160;
  if (width < minWidth || height < 240) return null;
  const follow = pixelRatio > 0;
  const automatic = desktop && zoom === "auto" && !follow;
  const zoomFactor = Number.isFinite(zoom) && zoom > 0 ? zoom : 1;
  let scale = !follow && desktop && Number.isFinite(density) && density >= 1 && density <= 8
    ? density : density === 1.5 ? 1.5 : 2;
  let ratio = scale / zoomFactor;
  if (follow) ratio = Math.max(1, Math.max(1, Math.min(2, pixelRatio)) * scale / 2);
  // Keep the smooth Desktop budget separate from the browser and from the
  // native automatic mode. Fixed-density legacy guests retain their sizing.
  const budget = desktop && follow && density === 1.5 ? smoothDesktopPixels
    : automatic ? 12_000_000 : Infinity;
  const widthLimit = Math.min(8192, Math.floor(budget / 240));
  const heightLimit = Math.min(8192, Math.floor(budget / minWidth));
  const limit = Math.min(1, widthLimit / (width * ratio), heightLimit / (height * ratio),
    Math.sqrt(budget / (width * height * ratio * ratio)));
  // Chromium applies a density in steps of 1/64.
  if (follow) scale = Math.round(Math.max(0.75, Math.min(4, ratio * limit * zoomFactor)) * 64) / 64;
  return {
    width: Math.max(desktop ? minWidth : Math.ceil(minWidth * scale), Math.floor(width * ratio * limit)),
    height: Math.max(desktop ? 240 : Math.ceil(240 * scale), Math.floor(height * ratio * limit)),
    ...(follow ? { scale } : {}),
  };
}

// Count display cycles containing new canvas pixels. Several RFB rectangles
// or updates can arrive before the host has an opportunity to show them.
export function displayFrameStats(view = window) {
  const windowMs = 5000;
  const start = view.performance.now();
  const frames = [];
  let pending = null, width = 0, height = 0;
  const expire = (now) => {
    while (frames.length && frames[0] <= now - windowMs) frames.shift();
  };
  return {
    updated(w, h) {
      width = w;
      height = h;
      if (pending !== null) return;
      pending = view.requestAnimationFrame((time) => {
        pending = null;
        expire(time);
        frames.push(time);
      });
    },
    snapshot() {
      const now = view.performance.now();
      if (!width || !height || now - start < 1000) return null;
      expire(now);
      const intervals = frames.slice(1).map((time, i) => time - frames[i]).sort((a, b) => a - b);
      return {
        fps: Math.round(1000 * frames.length / Math.min(windowMs, now - start)),
        p95: intervals.length ? Math.round(intervals[Math.ceil(intervals.length * 0.95) - 1]) : null,
        width, height,
      };
    },
    dispose() {
      if (pending !== null) view.cancelAnimationFrame(pending);
    },
  };
}

// Reports that the window moved to a screen of another density, or that the
// page zoom changed. A media query matches one ratio only, so each change
// registers the next. Returns the function that stops watching.
export function watchPixelRatio(changed, view = window) {
  let query, stopped = false;
  const update = () => {
    if (stopped) return;
    listen();
    changed();
  };
  const listen = () => {
    query = view.matchMedia(`(resolution: ${view.devicePixelRatio}dppx)`);
    // Older WebKit has no events here; the next window resize still adapts.
    query.addEventListener?.("change", update, { once: true });
  };
  listen();
  return () => { stopped = true; query.removeEventListener?.("change", update); };
}

// Serialize guest changes: a slow old request must finish before the newest
// size is applied. Failed changes get bounded retries even without another
// window resize. Disposing never starts another request.
export function displaySizeSync(resize, { onError = () => {}, onSuccess = () => {}, delay = 160 } = {}) {
  let desired, applied = "", timer, busy = false, disposed = false, retries = 0;
  const key = (size) => size ? `${size.width}x${size.height}@${size.scale ?? ""}` : "";
  const schedule = (ms) => { clearTimeout(timer); timer = setTimeout(apply, ms); };
  async function apply() {
    timer = null;
    if (disposed || busy || !desired || key(desired) === applied) return;
    const target = desired;
    let retryDelay;
    busy = true;
    try {
      await resize(target);
      if (!disposed) {
        applied = key(target);
        if (key(desired) === applied) { retries = 0; onSuccess(); }
      }
    } catch (error) {
      if (!disposed && key(desired) === key(target)) {
        onError(error);
        if (retries < 3) retryDelay = 500 * 2 ** retries++;
      }
    } finally {
      busy = false;
      if (!disposed) {
        if (key(desired) !== key(target)) schedule(delay);
        else if (retryDelay !== undefined) schedule(retryDelay);
      }
    }
  }
  return {
    update(size) {
      if (disposed || !size || key(size) === key(desired)) return;
      desired = size;
      // Replace a retry timer, but let an ordinary resize tick fire during a drag.
      if (!busy && (timer == null || retries > 0)) schedule(delay);
      retries = 0;
    },
    retry() { if (!disposed) { applied = ""; retries = 0; schedule(0); } },
    dispose() { disposed = true; clearTimeout(timer); },
  };
}
