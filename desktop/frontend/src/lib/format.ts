import { format, startOfDay, subDays } from "date-fns"
import type { Attempt, Entry } from "@/types"

export function money(raw: string | bigint | undefined, currency = "CNY", plus = false) {
  if (raw === undefined || raw === "") return "—"
  const n = BigInt(raw)
  const abs = n < 0n ? -n : n
  const whole = (abs / 1_000_000_000n).toLocaleString("en-US")
  const digits = (abs % 1_000_000_000n).toString().padStart(9, "0").replace(/0+$/, "").padEnd(2, "0")
  return (
    (n < 0n ? "−" : plus && n > 0n ? "+" : "") + (currency === "USD" ? "$" : "¥") + whole + "." + digits
  )
}

export function spending(entries: Entry[], days: number, now = new Date()) {
  const end = startOfDay(now)
  const series = Array.from({ length: days }, (_, i) => {
    const date = subDays(end, days - i - 1)
    return { date: format(date, "yyyy-MM-dd"), label: format(date, "MM/dd"), total: 0n, value: 0 }
  })
  const byDate = new Map(series.map((day) => [day.date, day]))
  for (const entry of entries) {
    if (!entry.reason.startsWith("billing:")) continue
    const day = byDate.get(format(entry.created_at * 1000, "yyyy-MM-dd"))
    if (day) day.total -= BigInt(entry.delta_nanos)
  }
  for (const day of series) day.value = Number(day.total) / 1e9
  return {
    series,
    total: series.reduce((v, d) => v + d.total, 0n),
    firstDate: subDays(end, days - 1).getTime() / 1000,
  }
}
export const states: Record<string, string> = {
  completed: "已完成",
  prepared: "等待中",
  dispatching: "发送中",
  streaming: "进行中",
  failed: "已失败",
  cancelled: "已取消",
  interrupted: "已中断",
}
export function isActive(a: Attempt) {
  return ["prepared", "dispatching", "streaming"].includes(a.state)
}
export function byteSize(n: number) {
  if (n < 1024) return n + " B"
  return n >= 1048576 ? (n / 1048576).toFixed(1) + " MB" : (n / 1024).toFixed(1) + " KB"
}
export function errorText(err: unknown) {
  const msg = err instanceof Error ? err.message : String(err)
  const codes: Record<string, string> = {
    legacy_unreadable: "无法安全读取旧版状态，请检查配置目录权限后重试",
    legacy_changed: "旧版状态已变化，请重新确认",
    legacy_archive: "备份失败，旧版状态保持不变。请检查磁盘空间和目录权限",
    legacy_marker: "无法归档旧版占位文件，请检查文件权限后重试",
    legacy_save: "恢复未完成，已保留备份。请刷新后重试",
    profile_changed: "服务器选择已变化，请刷新",
    profile_missing: "服务器选择已变化，请刷新",
    profile_state_invalid: "服务器配置损坏，原文件已保留",
    profile_selection_invalid: "服务器配置损坏，原文件已保留",
    profile_entry_invalid: "服务器配置损坏，原文件已保留",
    invalid_account: "账户不可用，请检查登录信息",
    invalid_api_key: "请填写 43 位 API Key",
    invalid_response: "服务器返回了无效数据",
    invalid_wallet: "服务器返回了无效数据",
    invalid_ledger: "服务器返回了无效数据",
    invalid_page: "服务器返回了无效数据",
    invalid_bill: "服务器返回了无效数据",
    invalid_settlement: "服务器返回了无效数据",
    keyring_cleanup: "配置已更新，请检查系统密钥库中的旧条目",
    native_recovery_running: "请先关闭应用再恢复原生凭证",
    native_session_busy: "另一个应用会话仍在运行，请关闭后重试",
    native_profile_conflict: "原生登录在运行中发生变化，备份已保留，请检查环境诊断",
    native_backup_invalid: "原凭证备份异常，已停止恢复并保留文件",
    launch_selection_changed: "服务器选择已变化，请刷新后重新启动",
    native_launch_revision: "服务器选择已变化，请刷新后重新启动",
    native_gateway_unsupported: "此应用尚未支持服务器模式，请切换本地模式",
    native_worker_timeout: "应用启动超时，请查看环境诊断",
    native_worker_failed: "应用启动失败，请查看环境诊断",
    app_launch_failed: "启动失败，请检查应用路径",
    launch_busy: "应用正在启动，请稍候",
    unauthorized: "服务器已拒绝密钥，请重新登录",
    gateway_unavailable: "无法连接服务器，请检查地址和网络",
    invalid_server: "请填写 HTTPS 服务器地址，不含路径",
    invalid_target_path: "请选择有效的应用程序",
    unknown_app: "此版本不支持所选应用",
    unsupported_target: "此版本不支持所选应用",
    forbidden: "当前账户无权限查看该记录",
    keyring_locked: "无法访问系统密钥库，请先解锁",
    keyring_unavailable: "无法访问系统密钥库，请先解锁",
    profile_exists: "该名称已存在，请编辑已有服务器",
    stale_profile: "服务器选择已变化，请刷新",
    already_running: "应用已经在运行",
    rate_limited: "请稍后重试",
    report_exists: "请选择新文件名，已有文件不会被覆盖",
  }
  for (const [code, label] of Object.entries(codes)) if (msg.includes(code + ":")) return label
  const http = msg.match(/server_response: HTTP (\d{3})/)
  if (http) return "HTTP " + http[1]
  return "无法完成操作"
}
