// Official Pi Runtime Sidecar Worker for google-ultra-cpa-plugin.
// Zero OAuth client secrets or provider credentials are embedded in this file;
// all Google OAuth and model calls execute through the user's installed @earendil-works/pi-coding-agent package.

import { join } from "node:path";
import { pathToFileURL } from "node:url";

const MAGIC = Buffer.from("GUP1", "ascii");
const MAX_FRAME_BYTES = 32 * 1024 * 1024;

// Capture the genuine libuv-backed stdout writer BEFORE redirecting process.stdout.write
// and console.* to stderr so library logs never touch fd 1 while large GUP1 frames
// stream through libuv's EAGAIN-safe non-blocking queue without partial-write aborts.
const rawStdout = process.stdout;
const rawStdoutWrite = rawStdout.write.bind(rawStdout);
process.stdout.write = process.stderr.write.bind(process.stderr);

const logErr = (...args) => {
  try {
    const line = args.map((a) => (typeof a === "string" ? a : JSON.stringify(a))).join(" ");
    process.stderr.write(line + "\n");
  } catch {
    // ignore formatting errors
  }
};
console.log = logErr;
console.info = logErr;
console.debug = logErr;
console.warn = logErr;

const outboundFrames = [];
let waitingDrain = false;
let stdoutBroken = false;
const drainCallbacks = [];

rawStdout.on("error", () => {
  stdoutBroken = true;
  process.exit(0);
});

function pumpOutbound() {
  if (stdoutBroken || waitingDrain) return;
  while (outboundFrames.length > 0) {
    const frame = outboundFrames.shift();
    const ok = rawStdoutWrite(frame);
    if (!ok) {
      waitingDrain = true;
      rawStdout.once("drain", () => {
        waitingDrain = false;
        pumpOutbound();
      });
      return;
    }
  }
  while (drainCallbacks.length > 0) {
    const cb = drainCallbacks.shift();
    try {
      cb();
    } catch {
      // ignore
    }
  }
}

function sendFrame(obj) {
  if (stdoutBroken) return;
  const payload = Buffer.from(JSON.stringify(obj), "utf8");
  if (payload.length > MAX_FRAME_BYTES) {
    throw new Error(`Outbound frame exceeds ${MAX_FRAME_BYTES} bytes`);
  }
  const frame = Buffer.allocUnsafe(8 + payload.length);
  MAGIC.copy(frame, 0);
  frame.writeUInt32BE(payload.length, 4);
  payload.copy(frame, 8);
  outboundFrames.push(frame);
  pumpOutbound();
}

function waitStdoutFlushed() {
  if (stdoutBroken || (outboundFrames.length === 0 && !waitingDrain)) {
    return Promise.resolve();
  }
  return new Promise((resolve) => {
    drainCallbacks.push(resolve);
  });
}

// Host RPC calls initiated by worker -> Go (e.g. transactional cred_commit).
let hostSeq = 0;
const pendingHostCalls = new Map();

function callHost(op, params) {
  const id = `w_${++hostSeq}`;
  return new Promise((resolve, reject) => {
    pendingHostCalls.set(id, { resolve, reject });
    sendFrame({ type: "host_req", id, op, params });
  });
}

// Loaded official Pi SDK modules.
let piModules = null;
let configuredPkgDir = "";

async function ensurePiLoaded(pkgDir, proxyUrl) {
  if (piModules && configuredPkgDir === pkgDir) {
    return piModules;
  }
  const rootMod = await import(pathToFileURL(join(pkgDir, "dist", "index.js")).href);
  const authMod = await import(pathToFileURL(join(pkgDir, "dist", "core", "auth-storage.js")).href);
  const httpMod = await import(pathToFileURL(join(pkgDir, "dist", "core", "http-dispatcher.js")).href);
  const idMod = await import(pathToFileURL(join(pkgDir, "dist", "core", "client-identity.js")).href);

  if (proxyUrl && typeof httpMod.applyHttpProxySettings === "function") {
    httpMod.applyHttpProxySettings(proxyUrl);
  }
  if (typeof httpMod.configureHttpDispatcher === "function") {
    httpMod.configureHttpDispatcher();
  }

  configuredPkgDir = pkgDir;
  piModules = {
    ModelRuntime: rootMod.ModelRuntime,
    VERSION: rootMod.VERSION || "unknown",
    AuthStorage: authMod.AuthStorage,
    getClientIdentity: idMod.getClientIdentity,
  };
  return piModules;
}

// Transactional per-(accountId, grantGeneration) AuthStorage backend.
class TransactionalAccountBackend {
  constructor(accountId, grantGeneration, initialCredObj) {
    this.accountId = accountId;
    this.grantGeneration = grantGeneration;
    this.value = JSON.stringify({ "google-ai-ultra": initialCredObj });
    this.chain = Promise.resolve();
  }

  seedIfFresher(credObj) {
    if (!credObj) return;
    try {
      const parsed = JSON.parse(this.value || "{}")["google-ai-ultra"];
      if (
        !parsed ||
        Number(credObj.expires || 0) > Number(parsed.expires || 0) ||
        (Number(credObj.expires || 0) === Number(parsed.expires || 0) &&
          credObj.dpopNonce &&
          credObj.dpopNonce !== parsed.dpopNonce)
      ) {
        this.value = JSON.stringify({ "google-ai-ultra": credObj });
      }
    } catch {
      this.value = JSON.stringify({ "google-ai-ultra": credObj });
    }
  }

  withLock(fn) {
    const { result, next } = fn(this.value);
    if (next !== undefined) {
      this.value = next;
    }
    return result;
  }

  withLockAsync(fn, options) {
    const prev = this.chain;
    const run = (async () => {
      await prev.catch(() => {});
      options?.signal?.throwIfAborted?.();
      const { result, next } = await fn(this.value);
      options?.signal?.throwIfAborted?.();
      if (next !== undefined) {
        const parsedMap = JSON.parse(next);
        const updatedUltra = parsedMap["google-ai-ultra"];
        if (updatedUltra) {
          await callHost("cred_commit", {
            account_id: this.accountId,
            grant_generation: this.grantGeneration,
            credential: updatedUltra,
          });
        }
        this.value = next;
      }
      return result;
    })();
    this.chain = run.catch(() => {});
    return run;
  }
}

// Single-flight cache of warm ModelRuntime instances keyed by `${accountId}:${grantGeneration}`.
const accountRuntimes = new Map();
const accountRuntimePending = new Map();
const highestGenerationByAccount = new Map();

async function getAccountRuntime(mods, accountId, grantGeneration, credential) {
  const gen = Number(grantGeneration || 1);
  const highest = highestGenerationByAccount.get(accountId) || 0;
  if (highest > gen) {
    throw new Error(`Stale account grant generation ${gen} (current ${highest})`);
  }
  if (gen > highest) {
    highestGenerationByAccount.set(accountId, gen);
    // Evict strictly older generations only; never evict equal or newer generations.
    for (const [k, val] of accountRuntimes.entries()) {
      if (val.accountId === accountId && val.gen < gen) {
        accountRuntimes.delete(k);
        void val.rt.settleCredentialWrites?.().catch(() => {});
      }
    }
  }

  const key = `${accountId}:${gen}`;
  const existing = accountRuntimes.get(key);
  if (existing) {
    existing.backend.seedIfFresher(credential);
    return existing.rt;
  }

  let inflight = accountRuntimePending.get(key);
  if (!inflight) {
    const backend = new TransactionalAccountBackend(accountId, gen, credential);
    const store = mods.AuthStorage.fromStorage(backend);
    inflight = (async () => {
      const rt = await mods.ModelRuntime.create({
        credentials: store,
        modelsPath: null,
        allowModelNetwork: false,
        refreshOnCreate: false,
      });
      const entry = { accountId, gen, rt, backend };
      // Only publish if no newer generation superseded us while creating.
      if ((highestGenerationByAccount.get(accountId) || 0) <= gen) {
        accountRuntimes.set(key, entry);
      }
      return entry;
    })();
    accountRuntimePending.set(key, inflight);
    inflight.finally(() => {
      accountRuntimePending.delete(key);
    }).catch(() => {});
  }

  const created = await inflight;
  created.backend.seedIfFresher(credential);
  return created.rt;
}

function parseReqSeq(reqId) {
  const m = /^g_(\d+)$/.exec(String(reqId || ""));
  return m ? Number(m[1]) : 0;
}

const activeStreams = new Map();
const activeLogins = new Map();
let shuttingDown = false;

async function settleAllRuntimes() {
  const pendingEntries = await Promise.allSettled([...accountRuntimePending.values()]);
  const allEntries = [...accountRuntimes.values()];
  for (const p of pendingEntries) {
    if (p.status === "fulfilled" && p.value?.rt) {
      allEntries.push(p.value);
    }
  }
  await Promise.allSettled(allEntries.map((entry) => entry.rt.settleCredentialWrites?.()));
}

async function handleRequest(msg) {
  const { id, op, params = {} } = msg;

  switch (op) {
    case "init": {
      const mods = await ensurePiLoaded(params.pkg_dir, params.proxy_url || "");
      const probeRt = await mods.ModelRuntime.create({
        credentials: mods.AuthStorage.inMemory({}),
        modelsPath: null,
        allowModelNetwork: false,
        refreshOnCreate: false,
      });
      const models = (probeRt.getModels("google-ai-ultra") || []).map((m) => ({
        id: m.id,
        name: m.name || m.id,
        context_window: m.contextWindow || 1048576,
        max_tokens: m.maxTokens || 65536,
        input: Array.isArray(m.input) ? m.input : ["text"],
        thinking_levels: Object.entries(m.thinkingLevelMap || {})
          .filter(([, v]) => typeof v === "string" && v.length > 0)
          .map(([k]) => k),
      }));
      return {
        pi_version: mods.VERSION,
        node_version: process.version,
        models,
      };
    }

    case "login_start": {
      if (!piModules) throw new Error("Worker not initialized");
      if (shuttingDown) throw new Error("Worker is shutting down");
      const sessionId = String(params.session_id || id);
      const controller = new AbortController();
      let resolveManual;
      let rejectManual;
      const manualPromise = new Promise((res, rej) => {
        resolveManual = res;
        rejectManual = rej;
      });
      manualPromise.catch(() => {});

      activeLogins.set(sessionId, {
        abort: () => {
          controller.abort();
          rejectManual?.(new Error("Login cancelled"));
        },
        submit: (url) => resolveManual?.(url),
      });

      const loginRt = await piModules.ModelRuntime.create({
        credentials: piModules.AuthStorage.inMemory({}),
        modelsPath: null,
        allowModelNetwork: false,
        refreshOnCreate: false,
      });

      try {
        const credential = await loginRt.login("google-ai-ultra", "oauth", {
          signal: controller.signal,
          notify: (ev) => {
            sendFrame({ type: "event", id, event: "login_notify", payload: ev });
          },
          prompt: async (promptReq) => {
            sendFrame({
              type: "event",
              id,
              event: "login_prompt",
              payload: { message: promptReq.message || "", placeholder: promptReq.placeholder || "" },
            });
            const pSig = promptReq.signal
              ? AbortSignal.any([controller.signal, promptReq.signal])
              : controller.signal;
            if (pSig.aborted) throw new Error("Login cancelled");
            return await Promise.race([
              manualPromise,
              new Promise((_, rej) => {
                pSig.addEventListener("abort", () => rej(new Error("Login cancelled")), { once: true });
              }),
            ]);
          },
        });
        return { credential };
      } finally {
        activeLogins.delete(sessionId);
      }
    }

    case "login_submit": {
      const entry = activeLogins.get(String(params.session_id || ""));
      if (!entry) throw new Error("Sign-in session is no longer active");
      entry.submit(String(params.callback_url || ""));
      return { submitted: true };
    }

    case "login_cancel": {
      const entry = activeLogins.get(String(params.session_id || ""));
      if (entry) {
        activeLogins.delete(String(params.session_id || ""));
        entry.abort();
      }
      return { cancelled: true };
    }

    case "fetch_quota": {
      if (!piModules) throw new Error("Worker not initialized");
      if (shuttingDown) throw new Error("Worker is shutting down");
      const rt = await getAccountRuntime(
        piModules,
        String(params.account_id),
        Number(params.grant_generation || 1),
        params.credential,
      );
      const authRes = await rt.getAuth("google-ai-ultra", { minOAuthValidityMs: 120_000 });
      const headersRecord = authRes?.auth?.headers || {};
      const authHeader = Object.entries(headersRecord).find(([k]) => k.toLowerCase() === "authorization")?.[1];
      if (!authHeader) {
        throw new Error("No Authorization header resolved for google-ai-ultra");
      }
      const endpoint = params.quota_url || "https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota";
      const resp = await fetch(endpoint, {
        method: "GET",
        headers: {
          Authorization: authHeader,
          Accept: "application/json",
        },
        signal: AbortSignal.timeout(10_000),
      });
      const text = await resp.text();
      return { status: resp.status, body: text };
    }

    case "stream_chat": {
      if (!piModules) throw new Error("Worker not initialized");
      if (shuttingDown) throw new Error("Worker is shutting down");
      const controller = new AbortController();
      activeStreams.set(id, { ctrl: controller, seq: parseReqSeq(id) });

      let lastStatus = 0;
      let lastHeaders = {};
      try {
        const rt = await getAccountRuntime(
          piModules,
          String(params.account_id),
          Number(params.grant_generation || 1),
          params.credential,
        );
        if (controller.signal.aborted) {
          return {
            http_status: 0,
            http_headers: {},
            stop_reason: "aborted",
            raw_stop_reason: "",
            error_message: "Request was aborted",
            response_id: "",
            usage: null,
            content: [],
          };
        }
        const baseModel = rt.getModel("google-ai-ultra", String(params.physical_model_id));
        if (!baseModel) {
          throw new Error(`Unknown google-ai-ultra model: ${String(params.physical_model_id)}`);
        }
        const model = params.base_url_override
          ? { ...baseModel, baseUrl: String(params.base_url_override) }
          : baseModel;
        const streamOpts = {
          identity: piModules.getClientIdentity(),
          maxRetries: 0,
          signal: controller.signal,
          onResponse: (resp) => {
            lastStatus = resp.status || 0;
            lastHeaders = resp.headers || {};
            sendFrame({
              type: "event",
              id,
              event: "http_response",
              payload: { status: lastStatus, headers: lastHeaders },
            });
          },
          onProviderStreamEvent: (rawEv) => {
            sendFrame({
              type: "event",
              id,
              event: "provider_event",
              payload: rawEv,
            });
          },
        };
        if (params.reasoning) streamOpts.reasoning = String(params.reasoning);
        if (Number(params.max_tokens) > 0) streamOpts.maxTokens = Number(params.max_tokens);
        if (
          params.tool_choice === "auto" ||
          params.tool_choice === "none" ||
          params.tool_choice === "any"
        ) {
          streamOpts.toolChoice = params.tool_choice;
        }

        const evStream = rt.streamSimple(model, params.context, streamOpts);
        let finalMsg = null;
        for await (const ev of evStream) {
          if (ev.type === "done") {
            finalMsg = ev.message;
          } else if (ev.type === "error") {
            finalMsg = ev.error;
          }
        }
        if (!finalMsg) {
          finalMsg = await evStream.result();
        }
        return {
          http_status: lastStatus,
          http_headers: lastHeaders,
          stop_reason: finalMsg.stopReason,
          raw_stop_reason: finalMsg.rawStopReason || "",
          error_message: finalMsg.errorMessage || "",
          response_id: finalMsg.responseId || "",
          usage: finalMsg.usage || null,
          content: finalMsg.content || [],
        };
      } finally {
        activeStreams.delete(id);
      }
    }

    case "abort": {
      const entry = activeStreams.get(String(params.target_id || ""));
      if (entry) entry.ctrl.abort();
      return { aborted: Boolean(entry) };
    }

    case "abort_all_streams": {
      const maxSeq = Number(params.max_seq || 0);
      let count = 0;
      for (const [sid, entry] of activeStreams.entries()) {
        if (maxSeq <= 0 || entry.seq <= maxSeq) {
          entry.ctrl.abort();
          activeStreams.delete(sid);
          count++;
        }
      }
      return { aborted_count: count };
    }

    case "shutdown": {
      shuttingDown = true;
      for (const entry of activeStreams.values()) entry.ctrl.abort();
      activeStreams.clear();
      for (const entry of activeLogins.values()) entry.abort();
      activeLogins.clear();
      await settleAllRuntimes();
      return { ok: true };
    }

    default:
      throw new Error(`Unknown worker op: ${String(op)}`);
  }
}

function dispatchIncomingFrame(buf) {
  let msg;
  try {
    msg = JSON.parse(buf.toString("utf8"));
  } catch (err) {
    logErr("Invalid JSON frame from host:", String(err));
    process.exit(2);
    return;
  }

  if (msg.type === "host_res") {
    const pending = pendingHostCalls.get(msg.id);
    if (pending) {
      pendingHostCalls.delete(msg.id);
      if (msg.ok) pending.resolve(msg.result);
      else pending.reject(new Error(msg.error || "Host call failed"));
    }
    return;
  }

  if (msg.type === "req") {
    void (async () => {
      try {
        const result = await handleRequest(msg);
        sendFrame({ type: "res", id: msg.id, ok: true, result });
        if (msg.op === "shutdown") {
          await waitStdoutFlushed();
          process.exit(0);
        }
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        sendFrame({ type: "res", id: msg.id, ok: false, error: message });
      }
    })();
  }
}

// Binary frame reader on stdin with bounded credential settlement on EOF.
let readBuf = Buffer.alloc(0);

process.stdin.on("data", (chunk) => {
  readBuf = readBuf.length === 0 ? chunk : Buffer.concat([readBuf, chunk]);
  while (readBuf.length >= 8) {
    if (!readBuf.subarray(0, 4).equals(MAGIC)) {
      logErr("Protocol framing magic mismatch on stdin");
      process.exit(2);
      return;
    }
    const len = readBuf.readUInt32BE(4);
    if (len > MAX_FRAME_BYTES) {
      logErr(`Inbound frame length ${len} exceeds cap`);
      process.exit(2);
      return;
    }
    if (readBuf.length < 8 + len) {
      break;
    }
    const payload = readBuf.subarray(8, 8 + len);
    readBuf = readBuf.subarray(8 + len);
    dispatchIncomingFrame(payload);
  }
});

let eofHandled = false;
function handleStdinEOF() {
  if (eofHandled) return;
  eofHandled = true;
  shuttingDown = true;
  for (const entry of activeStreams.values()) entry.ctrl.abort();
  for (const entry of activeLogins.values()) entry.abort();
  if (pendingHostCalls.size === 0 && accountRuntimes.size === 0 && accountRuntimePending.size === 0) {
    process.exit(0);
    return;
  }
  const forceTimer = setTimeout(() => process.exit(0), 5000);
  forceTimer.unref?.();
  void settleAllRuntimes()
    .then(() => waitStdoutFlushed())
    .finally(() => process.exit(0));
}

process.stdin.on("end", handleStdinEOF);
process.stdin.on("close", handleStdinEOF);
process.stdin.on("error", () => process.exit(0));
process.stdin.resume();
