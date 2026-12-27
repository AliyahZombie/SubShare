// Available only to the Vite E2E dev server. Validate our fixtures against the
// actual generated Wails service signature, including new or renamed methods.
import type { Service as Bridge } from "@/bridge"
import type {
  AppState,
  Attempt,
  Entry,
  Installation,
  Preferences,
  Profile,
  Profiles,
  ClientKind,
} from "@/types"

type MockService = {
  [K in keyof typeof Bridge]: (
    ...args: Parameters<(typeof Bridge)[K]>
  ) => Promise<Awaited<ReturnType<(typeof Bridge)[K]>>>
}
const scenario = new URLSearchParams(location.search)
const empty = scenario.has("empty")
let nativePending = scenario.has("native-recovery")
let needsRecovery = scenario.has("legacy") && !sessionStorage.getItem("recovered")
let legacyRevision = "preview"
const legacy = () => ({
  pending: needsRecovery,
  has_profiles: scenario.has("legacy") || scenario.has("legacy-profiles"),
  has_backup: scenario.has("legacy-backup"),
  damaged: needsRecovery && scenario.has("damaged"),
  revision: needsRecovery ? legacyRevision : "",
})
const sample: Profile = { name: "studio", label: "Avery", server: "https://studio.example" }
let servers: Profile[] = empty ? [] : [sample]
let active = empty ? "local" : "studio"
let revision = 1
let prefs: Preferences = {
  theme: "light",
  language: "zh-CN",
  close_to_tray: true,
  app_id: sessionStorage.getItem("app_id") ?? undefined,
}
let auto = false
const apps = scenario.has("no-apps")
  ? []
  : [
      { id: "agy", name: "Antigravity", cli: true, desktop: true },
      ...(scenario.has("multi")
        ? [{ id: "example", name: "Example Studio", cli: false, desktop: true }]
        : []),
    ]
const runtime = new Map<string, AppState>()
let finishLaunch: (() => void) | undefined
const listeners = new Set<(s: AppState) => void>()
export function onAppState(fn: (s: AppState) => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}
const snapshot = (): Profiles => ({
  active_profile: active,
  profiles: [...servers],
  revision: active === "local" ? "" : "rev-" + revision,
})
function requireServer(r: string) {
  if (!r || r !== snapshot().revision) throw new Error("stale_profile: outdated selection")
  if (scenario.has("unauthorized")) throw new Error("unauthorized: rejected")
}
const install: Installation = {
  app_id: "agy",
  app: {
    kind: "app",
    status: "unverified_version",
    installed: true,
    source: "auto",
    compatible: "unverified",
    known_versions: "2.0.0",
    candidates: [],
    version: "2.40.0",
    resolved_path: "C:/Apps/Antigravity/Antigravity.exe",
  },
}
const installs = new Map(
  apps.map(({ id }) => {
    const v = structuredClone(install)
    v.app_id = id
    if (id === "example") {
      v.app.resolved_path = "D:/Example/Studio.exe"
      v.app.version = "3.0.0"
      v.app.status = "ready"
    }
    return [id, v]
  }),
)
function installation(id: string) {
  const value = installs.get(id)
  if (!value) throw new Error("unknown_app: unregistered test application")
  return value
}
const models = ["Hydrogen Low", "Gemini Flash", "Gemini Pro", "Hydrogen"]
let requests: Attempt[] = Array.from({ length: 14 }, (_, i) => ({
  id: "req_" + String(i).padStart(3, "0") + "_fixture",
  model: models[i % models.length],
  route: "generate",
  state: i === 0 ? "streaming" : i % 6 === 0 ? "failed" : "completed",
  error_code: i > 0 && i % 6 === 0 ? "unavailable" : "",
  metering_state: i === 0 ? "pending" : "final",
  source: "server",
  completeness: "complete",
  bytes_received: 4096 * (i + 1),
}))
function posting(n: number): Entry {
  const time = new Date()
  time.setHours(10, 0, 0, 0)
  time.setDate(time.getDate() - Math.floor(n / 2))
  const amount = [350, 130, 760, 400, 240, 590, 340, 420, 70, 380, 460, 210, 110, 150][n % 14]
  return {
    id: "posting-" + n,
    created_at: Math.trunc(+time / 1000),
    delta_nanos: String(-amount * 10_000_000),
    before_nanos: "130000000000",
    after_nanos: "123450000000",
    currency: "CNY",
    reason: n === 14 ? "older_entry" : "billing:req_" + String(n).padStart(3, "0"),
    version: String(101 - n),
  }
}
export const Service: MockService = {
  async Profiles() {
    return snapshot()
  },
  async Login(name, server, key, replace) {
    if (key.startsWith("B")) throw new Error("unauthorized: rejected")
    if (!replace && servers.some((p) => p.name === name)) throw new Error("profile_exists: duplicate")
    servers = [...servers.filter((p) => p.name !== name), { name, server, label: "Casey" }]
    active = name
    revision++
    return snapshot()
  },
  async Select(name) {
    active = name
    revision++
    return snapshot()
  },
  async Remove(name) {
    servers = servers.filter((p) => p.name !== name)
    if (active === name) {
      active = "local"
      revision++
    }
    return snapshot()
  },
  async Account(r) {
    requireServer(r)
    return {
      username: active === "studio" ? "Avery" : "Casey",
      id: "user",
      role: "user",
      disabled: false,
    }
  },
  async Balance(r) {
    requireServer(r)
    return {
      currency: "CNY",
      available_nanos: scenario.has("maximum")
        ? "9223372036854775807"
        : active === "studio"
          ? "125380000000"
          : "56780000000",
      posted_nanos: "129380000000",
      open_holds_nanos: "4000000000",
      version: "101",
    }
  },
  async Ledger(r, cursor) {
    requireServer(r)
    if (cursor && cursor !== "88") throw new Error("invalid_cursor: unexpected cursor")
    return cursor
      ? { entries: [posting(14)], next_before_version: "" }
      : { entries: Array.from({ length: 14 }, (_, i) => posting(i)), next_before_version: "88" }
  },
  async Requests(r) {
    requireServer(r)
    return { attempts: requests }
  },
  async Bill(r, id) {
    requireServer(r)
    return {
      reservation: {
        attempt_id: id,
        phase: "settled",
        hold_nanos: "9876543210",
        charge_nanos: "1230000001",
        revision: 1,
        snapshot: { currency: "CNY", multiplier: "1" },
      },
      settlements: [
        {
          revision: 1,
          charge_nanos: "1230000001",
          delta_nanos: "1230000001",
          source: "server",
          created_at: 1775000000,
          completeness: "complete",
          usage: { input: 280, output: 180, cache_read: 22, total: 460, thoughts: null },
        },
      ],
    }
  },
  async Cancel(r, id) {
    requireServer(r)
    requests = requests.map((a) => (a.id === id ? { ...a, state: "cancelled" } : a))
  },
  async Models(r) {
    requireServer(r)
    return { models }
  },
  async Pool(r) {
    requireServer(r)
    return { available_credentials: 4 }
  },
  async LegacyStatus() {
    return legacy()
  },
  async RecoverLocal(revision) {
    if (scenario.has("legacy-change") && legacyRevision === "preview") legacyRevision = "changed"
    if (revision !== legacyRevision) throw new Error("legacy_changed: state changed")
    if (scenario.has("legacy-fail")) throw new Error("legacy_archive: could not back up")
    needsRecovery = false
    sessionStorage.setItem("recovered", "yes")
    return { status: legacy(), archive: "legacy-state-test.json.bak", marker_retired: true }
  },
  async NativeRecovery() {
    return { pending: nativePending, active: false }
  },
  async RecoverNative() {
    nativePending = false
    return { pending: false, active: false }
  },
  async Applications() {
    return apps
  },
  async Installation(id) {
    return structuredClone(installation(id))
  },
  async Launch(id, r) {
    const launchedProfile = active
    if (r && r !== snapshot().revision) throw new Error("launch_selection_changed: selection changed")
    installation(id)
    if (scenario.has("late") && id === "agy") {
      await new Promise<void>((resolve) => {
        finishLaunch = resolve
      })
    }
    const state = {
      app_id: id,
      phase: "running",
      pid: id === "agy" ? 2468 : 5432,
      mode: r ? "server" : "local",
      profile: r ? launchedProfile : "",
    }
    runtime.set(id, state)
    for (const fn of listeners) fn(state)
    return state
  },
  async AppState(id) {
    installation(id)
    return runtime.get(id) ?? { app_id: id, phase: "idle", pid: 0 }
  },
  async Autostart() {
    return auto
  },
  async SetAutostart(enabled) {
    auto = enabled
  },
  async Preferences() {
    return prefs
  },
  async SavePreferences(p) {
    prefs = { ...p }
    if (p.app_id) sessionStorage.setItem("app_id", p.app_id)
    if (p.app_id === "example") finishLaunch?.()
  },
  async Diagnostics() {
    return {
      version: "0.1.0",
      platform: "windows/amd64",
      client: "desktop" as ClientKind,
      state_dir: "C:/Users/Avery/.subshare",
      storage: "system_keyring",
    }
  },
  async PickApp(id) {
    if (id === "example") return "C:/Chosen/Studio.exe"
    return "D:/Antigravity/Antigravity.exe"
  },
  async SaveAppPath(id, path) {
    const current = installation(id)
    current.app.configured_path = path
    current.app.resolved_path =
      path || (id === "agy" ? "C:/Apps/Antigravity/Antigravity.exe" : "D:/Example/Studio.exe")
    return structuredClone(current)
  },
  async ExportReport(id) {
    installation(id)
    return true
  },
  async Quit() {
    document.title = "closed"
  },
}
