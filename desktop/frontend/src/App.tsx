import { lazy, Suspense, useEffect, useRef, type ReactNode } from "react"
import { HashRouter, NavLink, Route, Routes, useLocation } from "react-router"
import { useIsFetching } from "@tanstack/react-query"
import {
  ArrowRotateRight,
  ChartLine,
  Display,
  FileText,
  Gear,
  LayoutCellsLarge,
  Server,
  Wallet,
} from "@gravity-ui/icons"
import { MotionConfig, LazyMotion, domAnimation, m } from "motion/react"
import { Toaster } from "sonner"
import { Plus, ServerOff } from "lucide-react"
import { useT } from "@/i18n"
import {
  useDesktopEvents,
  useProfiles,
  usePrefs,
  useAccount,
  useUI,
  useDiagnostics,
  queryClient,
} from "@/lib/queries"
import { cn } from "@/lib/utils"
import { Connect, Servers, Editor, ServerPicker } from "@/components/Servers"
import { Button } from "@/components/ui/button"
import { Tip, Failure, Wait } from "@/components/shared"
import { Home } from "@/components/Home"
import { RequestList, RequestDialog } from "@/components/Requests"
import { Environment, Settings } from "@/components/Settings"
import icon from "../../icon.png"

const Usage = lazy(() => import("@/components/Billing").then((m) => ({ default: m.Usage })))
const Billing = lazy(() => import("@/components/Billing").then((m) => ({ default: m.Billing })))
const nav = [
  { to: "/", key: "概览", Icon: LayoutCellsLarge },
  { to: "/usage", key: "使用统计", Icon: ChartLine },
  { to: "/requests", key: "请求记录", Icon: FileText },
  { to: "/billing", key: "账单明细", Icon: Wallet },
  { to: "/servers", key: "服务器", Icon: Server },
  { to: "/environment", key: "环境与诊断", Icon: Display },
  { to: "/settings", key: "设置", Icon: Gear },
]
function Remote({ children }: { children: ReactNode }) {
  const q = useProfiles()
  const account = useAccount()
  if (q.isPending) return <Wait />
  if (q.error) return <Failure error={q.error} retry={q.refetch} />
  if (!q.enabled) return <Connect />
  if (account.isPending) return <Wait />
  if (account.error) return null
  return <div key={q.revision}>{children}</div>
}
function Sidebar() {
  const t = useT()
  const p = useProfiles()
  const account = useAccount()
  const edit = useUI((s) => s.edit)
  const diagnostics = useDiagnostics()
  const menu = (start: number, end: number) =>
    nav.slice(start, end).map(({ to, key, Icon }) => (
      <NavLink
        key={to}
        to={to}
        end={to === "/"}
        className={({ isActive }) => cn("nav-item", isActive && "active")}
      >
        <Icon />
        <span>{t(key)}</span>
      </NavLink>
    ))
  return (
    <aside className="sidebar">
      <div className="brand">
        <img src={icon} alt="" />
        <strong>SubShare</strong>
      </div>
      <nav>
        <div className="nav-section">{t("工作区")}</div>
        {menu(0, 4)}
        <div className="nav-section">{t("管理")}</div>
        {menu(4, 6)}
      </nav>
      <div className="sidebar-bottom">
        {menu(6, 7)}
        <div className="profile-slot">
          {p.current ? (
            <>
              <span className="avatar">{p.current.label.slice(0, 1).toUpperCase()}</span>
              <div className="min-w-0">
                <strong className="block truncate">{p.current.label}</strong>
                <small className={account.error ? "text-destructive" : ""}>
                  {t(account.error ? "连接失败" : account.isPending ? "连接中" : "已连接")}
                </small>
              </div>
            </>
          ) : (
            <>
              <span className="avatar">
                <ServerOff size={17} />
              </span>
              <div className="min-w-0">
                <strong>{t("未连接")}</strong>
                <small>v{diagnostics.data?.version ?? "…"}</small>
              </div>
              <Tip text={t("添加服务器")}>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="ml-auto"
                  aria-label={t("添加服务器")}
                  onClick={() => edit(null)}
                >
                  <Plus />
                </Button>
              </Tip>
            </>
          )}
        </div>
      </div>
    </aside>
  )
}
function Layout() {
  const t = useT()
  useDesktopEvents()
  const loc = useLocation()
  const scroll = useRef<HTMLElement>(null)
  const busy = useIsFetching({ predicate: (q) => q.queryKey[0] !== "profiles" }) > 0
  const title = nav.find((v) => v.to === loc.pathname)?.key ?? "概览"
  const account = useAccount(true)
  const theme = usePrefs().data?.theme
  useEffect(() => {
    scroll.current?.scrollTo(0, 0)
  }, [loc.pathname])
  return (
    <>
      <div className="app-shell">
        <Sidebar />
        <main ref={scroll}>
          <div className="page-content">
            <header className="topbar">
              <h1>{t(title)}</h1>
              <div className="inline-flex items-center gap-2">
                <Tip text={t("刷新数据")}>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={t("刷新")}
                    disabled={busy}
                    onClick={() => queryClient.invalidateQueries()}
                  >
                    <ArrowRotateRight className={cn(busy && "animate-spin")} />
                  </Button>
                </Tip>
                <ServerPicker />
              </div>
            </header>
            {account.error && <Failure error={account.error} retry={account.refetch} />}
            <m.div
              key={loc.pathname}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.15 }}
            >
              <Suspense fallback={<Wait />}>
                <Routes>
                  <Route path="/" element={<Home />} />
                  <Route
                    path="/usage"
                    element={
                      <Remote>
                        <Usage />
                      </Remote>
                    }
                  />
                  <Route
                    path="/requests"
                    element={
                      <Remote>
                        <RequestList />
                      </Remote>
                    }
                  />
                  <Route
                    path="/billing"
                    element={
                      <Remote>
                        <Billing />
                      </Remote>
                    }
                  />
                  <Route path="/servers" element={<Servers />} />
                  <Route path="/environment" element={<Environment />} />
                  <Route path="/settings" element={<Settings />} />
                  <Route path="*" element={<Home />} />
                </Routes>
              </Suspense>
            </m.div>
          </div>
        </main>
      </div>
      <Editor />
      <RequestDialog />
      <Toaster
        position="bottom-right"
        theme={theme === "dark" || theme === "light" ? theme : "system"}
        richColors
        closeButton
      />
    </>
  )
}

export default function App() {
  return (
    <MotionConfig reducedMotion="user">
      <LazyMotion features={domAnimation}>
        <HashRouter>
          <Layout />
        </HashRouter>
      </LazyMotion>
    </MotionConfig>
  )
}
