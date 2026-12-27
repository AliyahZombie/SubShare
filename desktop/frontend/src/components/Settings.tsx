import { useMutation, useQuery } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  FolderOpen,
  Download,
  LogOut,
  Monitor,
  Sun,
  Moon,
  Languages,
  Power,
  ChevronRight,
} from "lucide-react"
import { Service } from "@/bridge"
import { useT } from "@/i18n"
import {
  useDiagnostics,
  useInstallation,
  usePrefs,
  useSetPrefs,
  useAppState,
  queryClient,
  installationKey,
} from "@/lib/queries"
import { LegacyRecovery } from "./LegacyRecovery"
import { ApplicationView, type ApplicationProps } from "./ApplicationView"
import { Button } from "./ui/button"
import { Card } from "./ui/card"
import { Label } from "./ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "./ui/select"
import { Switch } from "./ui/switch"
import { Badge } from "./ui/badge"
import { Tabs, TabsList, TabsTrigger } from "./ui/tabs"
import { Failure, Wait, Row } from "./shared"

export function Environment() {
  return (
    <div className="stack">
      <LegacyRecovery />
      <ApplicationView view={AppEnvironment} />
    </div>
  )
}

function AppEnvironment({ id, name, heading }: ApplicationProps) {
  const t = useT()
  const q = useInstallation(id)
  const d = useDiagnostics()
  const state = useAppState(id)
  const save = useMutation({
    mutationFn: async (pick: boolean) => {
      const path = pick ? await Service.PickApp(id) : ""
      if (pick && !path) return
      return Service.SaveAppPath(id, path)
    },
    onSuccess: (v) => {
      if (v) {
        queryClient.setQueryData(installationKey(v.app_id), v)
        toast.success(t("已保存"), { description: name })
      }
    },
  })
  const report = useMutation({
    mutationFn: () => Service.ExportReport(id),
    onSuccess: (done) => {
      if (done) toast.success(t("已导出诊断报告"), { description: name })
    },
  })
  if (q.isPending || d.isPending) return <Wait />
  if (d.error || !d.data) return <Failure error={d.error} retry={d.refetch} />
  const app = q.data?.app
  return (
    <div className="stack">
      <NativeRecovery id={id} running={state.data?.phase === "running"} />
      {q.error || !app ? (
        <Card className="panel settings">
          {heading}
          <Failure error={q.error} retry={q.refetch} />
        </Card>
      ) : (
        <Card className="panel settings">
          <div className="section-head">
            {heading}
            <Badge
              variant="secondary"
              className={
                app.status === "ready" ? "status good" : app.installed ? "status busy" : "status"
              }
            >
              <i />
              {t(app.status === "ready" ? "就绪" : app.installed ? "版本待验证" : "未检测到")}
            </Badge>
          </div>
          <Row title={t("当前路径")} value={app.resolved_path || app.configured_path || t("未设置")} />
          <Row title={t("应用版本")} value={app.version || "—"} />
          <Row
            title={t("运行状态")}
            value={
              state.data?.phase === "running"
                ? t("正在运行") + " · PID " + state.data.pid
                : state.data
                  ? t(state.data.phase === "starting" ? "启动中" : "空闲")
                  : "—"
            }
          />
          <Row
            title={t("接入方式")}
            value={
              state.data?.mode === "server"
                ? t("服务器") + " · " + state.data.profile
                : state.data?.mode === "external"
                  ? t("外部启动")
                  : t("本地模式")
            }
          />
          {state.data?.mode === "server" && (
            <>
              <Row title={t("服务器请求")} value={state.data.gateway_requests ?? 0} />
              <Row
                title={t("最近响应")}
                value={state.data.gateway_status ? "HTTP " + state.data.gateway_status : "—"}
              />
            </>
          )}
          {state.error && <Failure error={state.error} retry={state.refetch} />}
          {app.error_detail && <p className="notice error my-2">{app.error_detail}</p>}
          <div className="form-footer mt-5">
            <p>{t(app.env_override ? "已由环境变量指定应用路径" : "启动方式由服务器选择决定。")}</p>
            {!app.env_override && (
              <div className="flex gap-2">
                {app.configured_path && (
                  <Button variant="ghost" disabled={save.isPending} onClick={() => save.mutate(false)}>
                    {t("恢复自动检测")}
                  </Button>
                )}
                <Button variant="outline" onClick={() => save.mutate(true)} disabled={save.isPending}>
                  <FolderOpen />
                  {t("选择文件")}
                </Button>
              </div>
            )}
          </div>
        </Card>
      )}
      <Card className="panel settings">
        <h2>{t("运行环境")}</h2>
        <Row title={t("桌面端版本")} value={d.data.version} />
        <Row title={t("系统平台")} value={d.data.platform} />
        <Row title={t("密钥存储")} value={t("系统密钥库")} />
        <Row title={t("配置目录")} value={<code className="break-all">{d.data.state_dir}</code>} />
        <div className="form-footer mt-5">
          <p>{t("报告不含密钥、文件路径、账户和服务器地址。")}</p>
          <Button variant="outline" disabled={report.isPending} onClick={() => report.mutate()}>
            <Download />
            {t("导出诊断报告")}
          </Button>
        </div>
      </Card>
    </div>
  )
}

export function Settings() {
  const t = useT()
  const q = usePrefs()
  const d = useDiagnostics()
  const auto = useQuery({
    queryKey: ["autostart"],
    queryFn: () => Service.Autostart(),
    staleTime: 60_000,
  })
  const start = useMutation({
    mutationFn: (enabled: boolean) => Service.SetAutostart(enabled),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["autostart"] }),
  })
  const save = useSetPrefs()
  if (q.isPending) return <Wait />
  if (q.error || !q.data) return <Failure error={q.error} retry={q.refetch} />
  const prefs = q.data
  return (
    <div className="stack">
      <Card className="panel settings">
        <h2>{t("通用")}</h2>
        <div className="row">
          <span>
            <Sun />
            {t("外观")}
          </span>
          <Tabs value={prefs.theme} onValueChange={(theme) => save.mutate({ theme })}>
            <TabsList>
              <TabsTrigger disabled={save.isPending} value="system">
                <Monitor />
                {t("跟随系统")}
              </TabsTrigger>
              <TabsTrigger disabled={save.isPending} value="light">
                <Sun />
                {t("浅色")}
              </TabsTrigger>
              <TabsTrigger disabled={save.isPending} value="dark">
                <Moon />
                {t("深色")}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        </div>
        <div className="row">
          <span>
            <Languages />
            {t("语言")}
          </span>
          <Select
            value={prefs.language}
            disabled={save.isPending}
            onValueChange={(language) => save.mutate({ language })}
          >
            <SelectTrigger aria-label={t("语言")} className="min-w-36">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="zh-CN">简体中文</SelectItem>
              <SelectItem value="en">English</SelectItem>
            </SelectContent>
          </Select>
        </div>
      </Card>
      <Card className="panel settings">
        <h2>{t("启动与退出")}</h2>
        <div className="row">
          <Label htmlFor="login-launch">
            <Power />
            {t("登录系统时启动")}
            {auto.isError && <span className="subtext"> · {t("无法读取自启动状态")}</span>}
          </Label>
          <Switch
            id="login-launch"
            checked={!!auto.data}
            disabled={auto.isError || auto.isPending || start.isPending}
            onCheckedChange={(v) => start.mutate(v)}
          />
        </div>
        <div className="row">
          <Label htmlFor="tray">
            <ChevronRight />
            {t("关闭窗口后驻留托盘")}
          </Label>
          <Switch
            id="tray"
            disabled={save.isPending}
            checked={prefs.close_to_tray}
            onCheckedChange={(v) => save.mutate({ close_to_tray: v })}
          />
        </div>
      </Card>
      <Card className="panel settings">
        <h2>{t("关于")}</h2>
        <Row title="SubShare Desktop" value={d.data?.version ?? "—"} />
        <div className="form-footer mt-4">
          <p>Wails 3 · React 19 · shadcn/ui</p>
          <Button variant="outline" onClick={() => Service.Quit()}>
            <LogOut />
            {t("退出 SubShare")}
          </Button>
        </div>
      </Card>
    </div>
  )
}

function NativeRecovery({ id, running }: { id: string; running: boolean }) {
  const t = useT()
  const q = useQuery({
    queryKey: ["native-recovery", id],
    queryFn: () => Service.NativeRecovery(id),
    refetchOnWindowFocus: "always",
    staleTime: 5000,
  })
  const recover = useMutation({
    mutationFn: () => Service.RecoverNative(id),
    onSuccess: (status) => {
      queryClient.setQueryData(["native-recovery", id], status)
      void queryClient.invalidateQueries({ queryKey: ["runtime", id] })
      toast.success(t("原生凭证已恢复"))
    },
  })
  if (q.error) return <Failure error={q.error} retry={q.refetch} />
  if (!q.data?.pending || q.data.active) return null
  return (
    <Card className="panel">
      <h2>{t("上次运行尚未恢复")}</h2>
      <p className="text-sm text-muted-foreground">
        {t("原凭证备份已保留。关闭应用后，可在这里恢复。")}
      </p>
      {recover.error && <Failure error={recover.error} />}
      <Button disabled={running || recover.isPending} onClick={() => recover.mutate()}>
        {t(running ? "关闭应用后恢复" : "恢复上次运行")}
      </Button>
    </Card>
  )
}
