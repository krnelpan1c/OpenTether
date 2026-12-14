// OpenTether Desktop UI controller (zero external dependencies, 100% offline).

const $ = (id) => document.getElementById(id);

let appState = null;
let csrfToken = "";
let activeTab = localStorage.getItem("ot_tab") || "usb";
let selectedSerial = "";
let showQrOverride = false;
let toastTimer = null;

// --- Theme -------------------------------------------------------------------

function applyTheme(theme) {
  if (theme === "light" || theme === "dark") {
    document.documentElement.setAttribute("data-theme", theme);
  } else {
    document.documentElement.removeAttribute("data-theme");
    theme = "system";
  }
  localStorage.setItem("ot_theme", theme);
  document.querySelectorAll("#themeSegmented .seg-btn").forEach((b) => {
    b.classList.toggle("active", b.dataset.theme === theme);
  });
}

// --- API helpers -------------------------------------------------------------

async function apiGet(path) {
  const res = await fetch(path, { credentials: "same-origin" });
  if (!res.ok) throw new Error(await res.text());
  return res.json();
}

async function apiPost(path, body = {}) {
  const res = await fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers: {
      "Content-Type": "application/json",
      "X-OpenTether-CSRF": csrfToken,
    },
    body: JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `Request failed (${res.status})`);
  return data;
}

function showToast(msg) {
  const el = $("toast");
  el.textContent = msg;
  el.classList.remove("hidden");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add("hidden"), 2600);
}

// --- Formatting --------------------------------------------------------------

function formatRate(bps) {
  if (!bps || bps <= 0) return "0 B/s";
  if (bps >= 1 << 20) return `${(bps / (1 << 20)).toFixed(1)} MB/s`;
  if (bps >= 1 << 10) return `${(bps / (1 << 10)).toFixed(0)} KB/s`;
  return `${Math.round(bps)} B/s`;
}

function formatBytes(n) {
  if (!n || n <= 0) return "0 B";
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(2)} GB`;
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MB`;
  if (n >= 1 << 10) return `${(n / (1 << 10)).toFixed(0)} KB`;
  return `${n} B`;
}

// --- Rendering ---------------------------------------------------------------

function renderAll(st) {
  appState = st;
  if (st.csrfToken) csrfToken = st.csrfToken;

  $("versionBadge").textContent = st.version ? `v${st.version.replace(/^v/, "")}` : "Desktop";
  $("aboutVersion").textContent = st.version || "dev";
  $("verboseToggle").checked = !!st.verbose;

  // Linux promptless setcap helper
  if (st.promptlessHint) {
    $("linuxHintGroup").classList.remove("hidden");
    $("linuxHintCode").textContent = st.promptlessHint;
  } else {
    $("linuxHintGroup").classList.add("hidden");
  }

  renderHero(st);
  renderStats(st.stats, st.state === "connected");
  renderDevices(st);
  renderWifi(st);
  renderLogs(st.logs || []);
  syncTabs();
}

function renderHero(st) {
  const card = $("heroCard");
  card.dataset.state = st.state || "disconnected";

  const pill = $("statusPill");
  const title = $("heroTitle");
  const desc = $("heroDesc");
  const btn = $("primaryActionBtn");
  const chips = $("heroChips");
  const errBanner = $("errorBanner");
  const errText = $("errorText");
  const forgetBtn = $("forgetErrorBtn");

  chips.innerHTML = "";
  if (st.adapter) {
    const c = document.createElement("span");
    c.className = "chip mono";
    c.textContent = st.adapter;
    chips.appendChild(c);
  }
  if (st.state === "connected") {
    const c = document.createElement("span");
    c.className = "chip";
    c.textContent = st.ipv6 ? "IPv4 + IPv6" : "IPv4";
    chips.appendChild(c);
  }

  errBanner.classList.add("hidden");
  forgetBtn.classList.add("hidden");

  switch (st.state) {
    case "connected":
      pill.textContent = "Connected";
      title.textContent = st.phone || "Android phone";
      desc.textContent = "All traffic on this computer is now routed through your phone.";
      btn.textContent = "Disconnect";
      btn.className = "btn btn-stop btn-lg";
      btn.disabled = false;
      break;
    case "elevating":
      pill.textContent = "Permission needed";
      title.textContent = "Approve administrator prompt";
      desc.textContent = "OpenTether needs elevated access once to create its virtual network adapter.";
      btn.textContent = "Cancel";
      btn.className = "btn btn-tonal btn-lg";
      btn.disabled = false;
      break;
    case "connecting":
      pill.textContent = "Connecting";
      if (st.invite && st.invite.waiting) {
        title.textContent = "Waiting for QR scan…";
        desc.textContent = `Scan the QR code in OpenTether on your phone to join ${st.invite.ssid}.`;
      } else {
        title.textContent = "Waiting for phone…";
        desc.textContent = st.error || "Looking for your phone and setting up the encrypted tunnel.";
      }
      btn.textContent = "Cancel";
      btn.className = "btn btn-tonal btn-lg";
      btn.disabled = false;
      break;
    case "error":
      pill.textContent = "Error";
      title.textContent = "Connection stopped";
      desc.textContent = "Fix the issue below and try connecting again.";
      errText.textContent = st.error || "Unknown error.";
      errBanner.classList.remove("hidden");
      if (st.errorKind === "fingerprint_mismatch") {
        forgetBtn.classList.remove("hidden");
      }
      btn.textContent = "Try again";
      btn.className = "btn btn-primary btn-lg";
      btn.disabled = false;
      break;
    default:
      pill.textContent = "Disconnected";
      title.textContent = "Ready to connect";
      desc.textContent =
        activeTab === "usb"
          ? "Connect your Android phone over USB and turn on USB in OpenTether."
          : st.savedWifi && !showQrOverride
            ? `Ready to reconnect to ${st.savedWifi.name || st.savedWifi.ssid} over Wi-Fi Direct.`
            : "Scan the QR code below in OpenTether on your phone to pair over Wi-Fi Direct.";
      btn.textContent = activeTab === "wifi" && (!st.savedWifi || showQrOverride) ? "Wait for phone & connect" : "Connect";
      btn.className = "btn btn-primary btn-lg";
      btn.disabled = false;
      break;
  }
}

function renderStats(stats, visible) {
  const card = $("statsCard");
  if (!visible || !stats) {
    card.classList.add("hidden");
    return;
  }
  card.classList.remove("hidden");
  $("rateDown").textContent = formatRate(stats.rateDown);
  $("rateUp").textContent = formatRate(stats.rateUp);
  $("totalBytes").textContent = `${formatBytes((stats.bytesUp || 0) + (stats.bytesDown || 0))} total`;
  $("statTcp").textContent = String(stats.tcpActive || 0);
  $("statUdp").textContent = String(stats.udpFlows || 0);
  $("statDns").textContent = String(stats.dnsQueries || 0);

  renderSparkline(stats.history || []);
}

function renderSparkline(history) {
  const w = 360;
  const h = 64;
  if (!history.length) {
    $("sparkDownLine").setAttribute("d", "");
    $("sparkDownArea").setAttribute("d", "");
    $("sparkUpLine").setAttribute("d", "");
    return;
  }
  let maxVal = 64 * 1024; // 64 KB/s floor so idle noise stays flat
  for (const pt of history) {
    if (pt.down > maxVal) maxVal = pt.down;
    if (pt.up > maxVal) maxVal = pt.up;
  }
  const n = Math.max(history.length, 2);
  const step = w / (n - 1);
  const ptsDown = history.map((pt, i) => [i * step, h - 4 - (pt.down / maxVal) * (h - 10)]);
  const ptsUp = history.map((pt, i) => [i * step, h - 4 - (pt.up / maxVal) * (h - 10)]);

  const linePath = (pts) =>
    pts.map(([x, y], i) => `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`).join(" ");

  const downLine = linePath(ptsDown);
  $("sparkDownLine").setAttribute("d", downLine);
  $("sparkDownArea").setAttribute(
    "d",
    `${downLine} L${ptsDown[ptsDown.length - 1][0].toFixed(1)},${h} L0,${h} Z`
  );
  $("sparkUpLine").setAttribute("d", linePath(ptsUp));
}

function renderDevices(st) {
  const missing = $("adbMissingBox");
  const list = $("deviceList");
  missing.classList.toggle("hidden", !!st.adbFound);
  list.innerHTML = "";

  const devs = st.devices || [];
  if (!devs.length) {
    const empty = document.createElement("div");
    empty.className = "empty-devices";
    empty.textContent = st.adbFound
      ? "No USB phones detected yet. Plug in your phone and tap Refresh."
      : "adb is needed for standard USB mode.";
    list.appendChild(empty);
    return;
  }

  // Keep selectedSerial valid or default to the first ready device
  if (!devs.some((d) => d.Serial === selectedSerial)) {
    const ready = devs.find((d) => d.State === "device");
    selectedSerial = ready ? ready.Serial : devs[0].Serial;
  }

  for (const d of devs) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "device-item" + (d.Serial === selectedSerial ? " selected" : "");
    btn.addEventListener("click", () => {
      selectedSerial = d.Serial;
      renderDevices(appState);
    });

    const left = document.createElement("div");
    const name = document.createElement("div");
    name.className = "device-name";
    name.textContent = d.Model || "Android phone";
    const ser = document.createElement("div");
    ser.className = "device-serial";
    ser.textContent = d.Serial;
    left.append(name, ser);

    const badge = document.createElement("span");
    if (d.State === "device") {
      badge.className = "badge badge-ok";
      badge.textContent = "Ready";
    } else if (d.State === "unauthorized") {
      badge.className = "badge badge-warn";
      badge.textContent = "Allow on phone";
    } else {
      badge.className = "badge badge-muted";
      badge.textContent = d.State || "Offline";
    }

    btn.append(left, badge);
    list.appendChild(btn);
  }
}

function renderWifi(st) {
  const hasSaved = !!st.savedWifi;
  const showingQr = !hasSaved || showQrOverride || (st.invite && st.invite.waiting);

  $("wifiPairedView").classList.toggle("hidden", showingQr);
  $("wifiQrView").classList.toggle("hidden", !showingQr);
  $("backToPairedBtn").classList.toggle("hidden", !hasSaved);

  if (hasSaved) {
    $("pairedName").textContent = st.savedWifi.name || "Android phone";
    $("pairedSsid").textContent = st.savedWifi.ssid || st.savedWifi.host;
    $("pairedFp").textContent = st.savedWifi.shortFingerprint || "";
  }

  if (showingQr) {
    if (st.invite && st.invite.svg) {
      $("qrSvgHost").innerHTML = st.invite.svg;
      $("qrSsidChip").textContent = st.invite.ssid;
    } else {
      $("qrSvgHost").innerHTML = `<span class="qr-placeholder">Generating QR…</span>`;
      ensureQrInvite();
    }
    const waiting = !!(st.invite && st.invite.waiting && (st.state === "connecting" || st.state === "elevating"));
    $("waitPairBtn").textContent = waiting ? "Waiting for phone to scan…" : "Wait for phone & connect";
    $("waitPairBtn").disabled = waiting;
  }
}

let generatingInvite = false;
async function ensureQrInvite() {
  if (generatingInvite || !csrfToken) return;
  generatingInvite = true;
  try {
    await apiPost("/api/pair/invite");
  } catch (e) {
    showToast(e.message);
  } finally {
    generatingInvite = false;
  }
}

function renderLogs(logs) {
  const box = $("logBox");
  box.innerHTML = "";
  for (const l of logs) {
    appendLogLine(l);
  }
  box.scrollTop = box.scrollHeight;
}

function appendLogLine(l) {
  const box = $("logBox");
  const row = document.createElement("div");
  row.className = `log-line log-${l.level || "info"}`;
  const tm = document.createElement("span");
  tm.className = "log-time";
  tm.textContent = l.time || "";
  const msg = document.createElement("span");
  msg.textContent = l.message || "";
  row.append(tm, msg);
  box.appendChild(row);
  while (box.childElementCount > 300) {
    box.removeChild(box.firstElementChild);
  }
  box.scrollTop = box.scrollHeight;
}

function syncTabs() {
  $("tabUsb").classList.toggle("active", activeTab === "usb");
  $("tabUsb").setAttribute("aria-selected", String(activeTab === "usb"));
  $("tabWifi").classList.toggle("active", activeTab === "wifi");
  $("tabWifi").setAttribute("aria-selected", String(activeTab === "wifi"));
  $("usbPanel").classList.toggle("hidden", activeTab !== "usb");
  $("wifiPanel").classList.toggle("hidden", activeTab !== "wifi");
  if (appState && appState.state === "disconnected") {
    renderHero(appState);
  }
}

// --- Actions -----------------------------------------------------------------

async function handlePrimaryAction() {
  if (!appState) return;
  if (appState.state === "connected" || appState.state === "connecting" || appState.state === "elevating") {
    try {
      await apiPost("/api/disconnect");
    } catch (e) {
      showToast(e.message);
    }
    return;
  }

  try {
    if (activeTab === "usb") {
      await apiPost("/api/connect/usb", {
        serial: selectedSerial,
        endpoint: $("endpointInput").value.trim(),
        experimentalAOA: $("aoaToggle").checked,
      });
    } else {
      const useInvite = !appState.savedWifi || showQrOverride;
      const autoJoin = useInvite ? $("qrAutoJoinToggle").checked : $("autoJoinToggle").checked;
      await apiPost("/api/connect/wifi", { useInvite, autoJoin });
    }
  } catch (e) {
    showToast(e.message);
  }
}

async function refreshDevices() {
  try {
    await apiGet("/api/devices");
  } catch (e) {
    showToast(e.message);
  }
}

// --- Event wiring ------------------------------------------------------------

function wireEvents() {
  $("primaryActionBtn").addEventListener("click", handlePrimaryAction);

  $("tabUsb").addEventListener("click", () => {
    activeTab = "usb";
    localStorage.setItem("ot_tab", "usb");
    syncTabs();
    refreshDevices();
  });

  $("tabWifi").addEventListener("click", () => {
    activeTab = "wifi";
    localStorage.setItem("ot_tab", "wifi");
    syncTabs();
    if (appState && !appState.savedWifi && (!appState.invite || !appState.invite.svg)) {
      ensureQrInvite();
    }
  });

  $("refreshDevicesBtn").addEventListener("click", refreshDevices);

  $("pairNewBtn").addEventListener("click", async () => {
    showQrOverride = true;
    await ensureQrInvite();
    if (appState) renderWifi(appState);
  });

  $("backToPairedBtn").addEventListener("click", () => {
    showQrOverride = false;
    if (appState) renderWifi(appState);
  });

  $("regenQrBtn").addEventListener("click", async () => {
    try {
      await apiPost("/api/pair/invite");
      showToast("Generated new QR code");
    } catch (e) {
      showToast(e.message);
    }
  });

  $("waitPairBtn").addEventListener("click", async () => {
    try {
      await apiPost("/api/connect/wifi", {
        useInvite: true,
        autoJoin: $("qrAutoJoinToggle").checked,
      });
    } catch (e) {
      showToast(e.message);
    }
  });

  $("saveManualPairBtn").addEventListener("click", async () => {
    const uri = $("manualPairInput").value.trim();
    const msg = $("manualPairMsg");
    msg.classList.add("hidden");
    try {
      await apiPost("/api/pair/manual", { uri });
      $("manualPairInput").value = "";
      showQrOverride = false;
      showToast("Saved Wi-Fi pairing");
    } catch (e) {
      msg.textContent = e.message;
      msg.classList.remove("hidden");
    }
  });

  const doForget = async () => {
    try {
      await apiPost("/api/forget");
      showQrOverride = false;
      showToast("Forgot paired phones");
    } catch (e) {
      showToast(e.message);
    }
  };
  $("forgetWifiBtn").addEventListener("click", doForget);
  $("forgetAllBtn").addEventListener("click", doForget);
  $("forgetErrorBtn").addEventListener("click", doForget);

  $("verboseToggle").addEventListener("change", async (e) => {
    try {
      await apiPost("/api/verbose", { verbose: e.target.checked });
    } catch (err) {
      showToast(err.message);
    }
  });

  $("copyLogsBtn").addEventListener("click", async () => {
    const text = (appState?.logs || []).map((l) => `${l.time} [${l.level}] ${l.message}`).join("\n");
    try {
      await navigator.clipboard.writeText(text);
      showToast("Logs copied");
    } catch {
      showToast("Could not access clipboard");
    }
  });

  $("copyHintBtn").addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText($("linuxHintCode").textContent);
      showToast("Command copied");
    } catch {
      showToast("Could not access clipboard");
    }
  });

  $("quitBtn").addEventListener("click", async () => {
    try {
      await apiPost("/api/quit");
      showToast("Quitting OpenTether…");
      setTimeout(() => window.close(), 350);
    } catch (e) {
      showToast(e.message);
    }
  });

  // Modals
  $("logsBtn").addEventListener("click", () => $("logsModal").classList.remove("hidden"));
  $("settingsBtn").addEventListener("click", () => $("settingsModal").classList.remove("hidden"));
  document.querySelectorAll("[data-close]").forEach((btn) => {
    btn.addEventListener("click", () => $(btn.dataset.close).classList.add("hidden"));
  });
  document.querySelectorAll(".modal-backdrop").forEach((bd) => {
    bd.addEventListener("click", (e) => {
      if (e.target === bd) bd.classList.add("hidden");
    });
  });

  document.querySelectorAll("#themeSegmented .seg-btn").forEach((btn) => {
    btn.addEventListener("click", () => applyTheme(btn.dataset.theme));
  });
}

// --- Live SSE stream ---------------------------------------------------------

function connectSSE() {
  const es = new EventSource("/api/events");
  es.addEventListener("state", (e) => {
    try {
      const st = JSON.parse(e.data);
      if (st.savedWifi && showQrOverride && st.state === "connected") {
        showQrOverride = false;
      }
      renderAll(st);
    } catch {}
  });
  es.addEventListener("stats", (e) => {
    try {
      const stats = JSON.parse(e.data);
      if (appState) {
        appState.stats = stats;
        renderStats(stats, appState.state === "connected");
      }
    } catch {}
  });
  es.addEventListener("log", (e) => {
    try {
      const entry = JSON.parse(e.data);
      if (appState) {
        appState.logs = (appState.logs || []).concat(entry).slice(-300);
      }
      appendLogLine(entry);
    } catch {}
  });
}

// --- Boot --------------------------------------------------------------------

applyTheme(localStorage.getItem("ot_theme") || "system");
wireEvents();
connectSSE();
apiGet("/api/state").then((st) => {
  renderAll(st);
  refreshDevices();
}).catch(() => {});

// Poll USB devices gently every 4s while USB tab is visible and disconnected.
setInterval(() => {
  if (!document.hidden && activeTab === "usb" && appState && appState.state === "disconnected") {
    refreshDevices();
  }
}, 4000);
