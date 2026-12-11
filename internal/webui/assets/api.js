// API helpers for the launchpad UI. All request paths are relative so the UI works at
export class ApiError extends Error {
  constructor(message, status) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export async function api(method, path, body) {
  const opts = { method: method, headers: {} };
  const controller = method === "GET" ? new AbortController() : null;
  if (controller) opts.signal = controller.signal;
  if (body instanceof FormData) {
    opts.body = body;
  } else if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const timeout = controller ? setTimeout(() => controller.abort(), 20000) : null;
  let res, text;
  try {
    res = await fetch(path, opts);
    text = await res.text();
  } catch (err) {
    if (controller && controller.signal.aborted) {
      throw new ApiError("请求超时，请刷新重试", 0);
    }
    throw new ApiError("网络请求失败: " + (err && err.message ? err.message : String(err)), 0);
  } finally {
    clearTimeout(timeout);
  }
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch (err) {
      if (res.ok) throw new ApiError("服务返回了无法识别的数据，请刷新后重试", res.status);
    }
  }
  if (!res.ok) {
    throw new ApiError(data && data.error ? data.error : "HTTP " + res.status, res.status);
  }
  return data;
}

export function servicePath(key) {
  return "api/services/" + encodeURIComponent(key);
}

let iconEpoch = 0;
const iconRenderRevision = "2";

export function bumpIcons() {
  iconEpoch += 1;
}

const iconEpochs = new Map();

export function bumpIcon(key) {
  iconEpochs.set(key, (iconEpochs.get(key) || 0) + 1);
}

export function iconSrc(key, size) {
  let url = servicePath(key) + "/icon?size=" + size + "&render=" + iconRenderRevision;
  const keyEpoch = iconEpochs.get(key) || 0;
  if (keyEpoch > 0) { url += "&v=" + keyEpoch; }
  else if (iconEpoch > 0) { url += "&v=" + iconEpoch; }
  return url;
}

export function customIconSrc(id, name, size) {
  const path = id ? "api/icons/" + encodeURIComponent(id) : "api/icons/preview";
  let url = path + "?size=" + size + "&render=" + iconRenderRevision;
  if (!id) url += "&name=" + encodeURIComponent(name);
  if (iconEpoch > 0) url += "&v=" + iconEpoch;
  return url;
}
