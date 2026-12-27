import { lazy, Suspense } from "react"
import { Link } from "react-router"
import { useMutation } from "@tanstack/react-query"
import {
  AppWindow,
  ArrowUpRight,
  ChevronRight,
  FolderOpen,
  LoaderCircle,
  Play,
  SlidersHorizontal,
  CheckCircle2,
  Wallet,
  Layers,
} from "lucide-react"
import { toast } from "sonner"
import { useT } from "@/i18n"
import {
  queryClient,
  runtimeKey,
  useAppState,
  useAccount,
  useBalance,
  useInstallation,
  useProfiles,
  useRequests,
} from "@/lib/queries"
import { money } from "@/lib/format"
import { Service } from "@/bridge"
import { Button } from "./ui/button"
import { Card } from "./ui/card"
import { LegacyHint } from "./LegacyRecovery"
import { ApplicationView, type ApplicationProps } from "./ApplicationView"
import { Connect } from "./Servers"
import { RequestList } from "./Requests"
import { Failure, Tip, Wait } from "./shared"

const Trend = lazy(() => import("./Trend").then((m) => ({ default: m.Trend })))

function Launcher({ id, name, heading }: ApplicationProps) {
  const t = useT()
  const selected = useProfiles()
  const install = useInstallation(id)
  const runtime = useAppState(id)
  const launch = useMutation({
    mutationFn: () => Service.Launch(id, selected.revision),
    onSuccess: (state) => {
      // The child may already have exited before the launch response arrived.
      void queryClient.invalidateQueries({ queryKey: runtimeKey(state.app_id) })
      toast.success(t("应用已启动"), { description: name })
    },
  })
  const app = install.data?.app
  const busy = launch.isPending || runtime.data?.phase === "starting"
  const running = runtime.data?.phase === "running"
  return (
    <>
      <section className="hero">
        <div className="relative min-w-0 max-w-full">
          <div className="hero-meta">
            <span className="hero-mark">
              <AppWindow className="size-4" />
            </span>
            <span>{t("本地应用")}</span>
            {app?.version && (
              <>
                <b>·</b>
                <span>v{app.version}</span>
              </>
            )}
          </div>
          {heading}
          <p>
            {t(
              install.isPending
                ? "检测中"
                : !app?.installed
                  ? "未检测到"
                  : running
                    ? "应用运行中"
                    : selected.enabled
                      ? "通过所选服务器启动"
                      : "使用原生账户启动",
            )}
          </p>
          <div className="flex gap-2.5">
            {!install.isPending && !app?.installed ? (
              <Button asChild>
                <Link to="/environment">
                  <FolderOpen />
                  {t("选择应用")}
                </Link>
              </Button>
            ) : (
              <Button
                disabled={busy || running || !app?.installed || runtime.isPending || runtime.isError}
                onClick={() => launch.mutate()}
              >
                {busy ? (
                  <LoaderCircle className="animate-spin" />
                ) : running ? (
                  <CheckCircle2 />
                ) : (
                  <Play fill="currentColor" />
                )}
                {t(busy ? "启动中" : running ? "应用运行中" : "启动应用")}
              </Button>
            )}
            <Tip text={t("打开环境设置")}>
              <Button variant="outline" size="icon" asChild>
                <Link aria-label={t("打开环境设置")} to="/environment">
                  <SlidersHorizontal />
                </Link>
              </Button>
            </Tip>
          </div>
          {(runtime.data?.mode === "server"
            ? runtime.data.profile
            : !running && selected.enabled
              ? selected.current?.name
              : "") && (
            <p className="!mt-3 !mb-0 text-xs">
              {t(runtime.data?.mode === "server" ? "本次运行连接" : "启动时连接")} ·{" "}
              {runtime.data?.mode === "server" ? runtime.data.profile : selected.current?.name}
            </p>
          )}
          {running && runtime.data?.mode === "external" && (
            <p className="!mt-3 !mb-0 text-xs">
              {t("应用已在外部启动，关闭后可按当前服务器重新启动。")}
            </p>
          )}
        </div>
      </section>
      {runtime.error && <Failure error={runtime.error} retry={runtime.refetch} />}
      {install.error && <Failure error={install.error} retry={install.refetch} />}
    </>
  )
}
function Summary() {
  const t = useT()
  const balance = useBalance()
  const requests = useRequests(false)
  const rows = requests.data?.attempts ?? []
  const completed = rows.filter((r) => r.state === "completed").length
  if (balance.error) return <Failure error={balance.error} retry={balance.refetch} />
  return (
    <Card className="panel kpis summary-kpis">
      <Link to="/billing">
        <span>
          <Wallet />
          {t("可用余额")}
          <ArrowUpRight />
        </span>
        <strong>{money(balance.data?.available_nanos, balance.data?.currency)}</strong>
      </Link>
      <Link to="/requests">
        <span>
          <Layers />
          {t("最近请求")}
          <ChevronRight />
        </span>
        <strong>{requests.data ? rows.length : "—"}</strong>
      </Link>
      <Link to="/usage">
        <span>
          <CheckCircle2 />
          {t("已完成")}
          <ChevronRight />
        </span>
        <strong>{requests.data ? completed : "—"}</strong>
      </Link>
    </Card>
  )
}
export function Home() {
  const q = useProfiles()
  const account = useAccount()
  return (
    <div className="stack home">
      <LegacyHint />
      <ApplicationView view={Launcher} />
      {q.isPending ? (
        <Wait />
      ) : q.error ? (
        <Failure error={q.error} retry={q.refetch} />
      ) : !q.enabled ? (
        <Connect inline />
      ) : account.error ? null : account.isPending ? (
        <Wait />
      ) : (
        <>
          <Summary />
          <Suspense fallback={<Wait />}>
            <Trend compact />
          </Suspense>
          <RequestList compact />
        </>
      )}
    </div>
  )
}
