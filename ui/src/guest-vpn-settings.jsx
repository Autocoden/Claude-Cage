import React, { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { assertConnection, getClientContext } from "./client-context.mjs";
import { useTranslation } from "./interface-language.mjs";
import { SafetyMessage } from "./safety-message";
import { networkState } from "./safety-state.mjs";

function settingsDraft(value) {
  return {
    enabled: Boolean(value.enabled),
    device: value.device || "cage-forti0",
    gateway_host: value.gateway_host || "",
    gateway_port: String(value.gateway_port || 443),
    country_code: value.country_code || "",
  };
}

export function GuestVPNSettings({ status, value, onChange, onConfirm, onApplied, onDirty }) {
  const tr = useTranslation();
  const [draft, setDraft] = useState(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const request = useRef(null);
  const alive = useRef(true);
  const saved = settingsDraft(value);
  const form = draft || saved;
  const port = Number(form.gateway_port);
  const dirty = form.enabled !== saved.enabled || (form.enabled &&
    (form.device !== saved.device || form.gateway_host !== saved.gateway_host ||
      form.gateway_port !== saved.gateway_port || form.country_code !== saved.country_code));
  const valid = !form.enabled || (form.device.trim() && form.gateway_host.trim() &&
    Number.isInteger(port) && port >= 1 && port <= 65535 &&
    (!form.country_code || /^[A-Z]{2}$/.test(form.country_code)));
  const busy = pending || Boolean(status.job?.running);

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
      request.current?.abort();
    };
  }, []);
  useEffect(() => {
    onDirty(dirty);
    return () => onDirty(false);
  }, [dirty, onDirty]);

  const update = (field, input) => {
    setDraft({ ...form, [field]: input });
    setError("");
  };

  async function run(path, input, confirm) {
    if (busy || request.current) return;
    const connection = getClientContext().connection_id;
    const controller = new AbortController();
    const options = { signal: controller.signal };
    request.current = controller;
    setPending(true);
    setError("");
    try {
      if (confirm && !await onConfirm(confirm)) return;
      if (!alive.current || options.signal.aborted) return;
      assertConnection(connection);
      const accepted = await api(path, input, undefined, {}, options);
      if (!accepted.id) throw new Error(tr("操作未返回任务编号，请核对状态后重试。"));
      let job;
      do {
        await new Promise(resolve => setTimeout(resolve, 500));
        if (options.signal.aborted) return;
        assertConnection(connection);
        job = (await api("/status", undefined, undefined, {}, options)).job;
        if (job?.id !== accepted.id) throw new Error(tr("操作已被其他任务替代，请查看当前状态"));
      } while (job.running);
      if (path === "/guest-vpn") {
        onChange(await api("/guest-vpn", undefined, undefined, {}, options));
        if (job.settings_saved || (!job.error && !job.canceled)) setDraft(null);
      }
      await onApplied?.();
      if (job.error || job.canceled) throw new Error(job.error || tr("操作已取消，请核对状态后重试。"));
    } catch (e) {
      if (!options.signal.aborted) setError(e.message);
    } finally {
      if (request.current === controller) request.current = null;
      if (!options.signal.aborted) setPending(false);
    }
  }

  function apply(event) {
    event.preventDefault();
    if (!dirty || !valid) return;
    const input = form.enabled ? {
      ...form, device: form.device.trim(), gateway_host: form.gateway_host.trim(), gateway_port: port,
    } : { enabled: false };
    const confirm = status.vm_running ? {
      title: "重启环境并重新检测？",
      body: "当前终端会话将结束。请先保存文件，浏览器登录与项目文件会保留。",
      confirm: "保存并重启",
    } : null;
    void run("/guest-vpn", input, confirm);
  }

  return <form className="settings-card guest-vpn-settings" aria-label={tr("实例内 VPN")} onSubmit={apply}>
    <label className="settings-switch-row">
      <span className="settings-row-copy">
        <strong>{tr("实例内 VPN")}</strong>
        <small>{tr("通过当前虚拟机中的 VPN 出网。隧道断开时暂停外网。")}</small>
      </span>
      <input type="checkbox" role="switch" checked={form.enabled} disabled={busy}
        onChange={event => update("enabled", event.target.checked)} />
    </label>
    {form.enabled && <>
      <label className="settings-row">
        <span className="settings-row-copy">{tr("Linux VPN 接口")}</span>
        <span className="settings-row-control settings-row-control--wide">
          <input dir="ltr" value={form.device} maxLength={15} spellCheck={false} required disabled={busy}
            onChange={event => update("device", event.target.value)} />
        </span>
      </label>
      <label className="settings-row">
        <span className="settings-row-copy">{tr("VPN 网关主机名或 IP")}</span>
        <span className="settings-row-control settings-row-control--wide">
          <input dir="ltr" value={form.gateway_host} maxLength={253} spellCheck={false} required disabled={busy}
            placeholder="vpn.example.com" onChange={event => update("gateway_host", event.target.value)} />
        </span>
      </label>
      <label className="settings-row">
        <span className="settings-row-copy">{tr("端口")}</span>
        <span className="settings-row-control settings-row-control--wide">
          <input dir="ltr" type="number" min={1} max={65535} step={1} value={form.gateway_port} required disabled={busy}
            onChange={event => update("gateway_port", event.target.value)} />
        </span>
      </label>
      <label className="settings-row">
        <span className="settings-row-copy">{tr("预期出口国家代码")}</span>
        <span className="settings-row-control settings-row-control--wide">
          <input dir="ltr" value={form.country_code} maxLength={2} spellCheck={false} disabled={busy} placeholder="SG"
            onChange={event => update("country_code", event.target.value.toUpperCase())} />
        </span>
      </label>
    </>}
    {value.enabled && <div className="settings-row guest-vpn-guide">
      <div className="settings-row-copy">
        <strong role="status">{tr(networkState(status).label)}</strong>
        <small>{tr("在虚拟机内连接 OpenConnect 时，保留原端口与证书校验，并添加以下参数。")}</small>
        <code dir="ltr">--resolve {value.gateway_host}:127.0.0.1</code>
      </div>
      <button type="button" disabled={busy || dirty || !status.vm_running || !status.safety?.gate}
        onClick={() => run("/safety/check", {})}>{tr("重新检测")}</button>
    </div>}
    {(dirty || pending || error) && <div className="settings-row">
      <div className="settings-row-copy">
        {pending && <small role="status">{tr("正在处理…")}</small>}
        {error && <p className="error-message" role="alert"><SafetyMessage message={error} /></p>}
      </div>
      {dirty && <button type="submit" className="primary" disabled={busy || !valid}>{tr("应用设置")}</button>}
    </div>}
  </form>;
}
