import { useState, useId } from "react"
import { useMutation } from "@tanstack/react-query"
import { z } from "zod"
import { zodResolver } from "@hookform/resolvers/zod"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import {
  ArrowRight,
  Check,
  ChevronDown,
  Eye,
  EyeOff,
  Globe2,
  HardDrive,
  KeyRound,
  LoaderCircle,
  MoreHorizontal,
  Pencil,
  Plus,
  Server,
  Trash2,
} from "lucide-react"
import { Link } from "react-router"
import { useT } from "@/i18n"
import { Service } from "@/bridge"
import { acceptProfiles, useAccount, useProfiles, useSelect, useUI } from "@/lib/queries"
import { errorText } from "@/lib/format"
import type { Profile } from "@/types"
import { Button } from "./ui/button"
import { Card } from "./ui/card"
import { Badge } from "./ui/badge"
import { Label } from "./ui/label"
import { Input } from "./ui/input"
import { Dialog, DialogContent, DialogTitle, DialogDescription, DialogHeader } from "./ui/dialog"
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogCancel,
  AlertDialogAction,
} from "./ui/alert-dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  DropdownMenuSeparator,
  DropdownMenuLabel,
} from "./ui/dropdown-menu"
import { Failure, Wait } from "./shared"

const schema = z.object({
  name: z
    .string()
    .regex(/^[a-zA-Z0-9._-]{1,80}$/)
    .refine((v) => !["local", ".", ".."].includes(v)),
  server: z
    .string()
    .trim()
    .refine((s) => {
      try {
        const u = new URL(s)
        const loopback = ["localhost", "127.0.0.1", "[::1]"].includes(u.hostname)
        return (
          !/[?#]/.test(s) &&
          u.port !== "0" &&
          !!u.host &&
          !u.username &&
          !u.password &&
          !u.search &&
          !u.hash &&
          u.pathname === "/" &&
          (u.protocol === "https:" || (loopback && u.protocol === "http:"))
        )
      } catch {
        return false
      }
    }),
  key: z
    .string()
    .trim()
    .regex(/^[A-Za-z0-9_-]{43}$/),
})
type Fields = z.infer<typeof schema>

export function ServerForm({ profile, onDone }: { profile?: Profile | null; onDone?: () => void }) {
  const t = useT()
  const [show, setShow] = useState(false)
  const uid = useId()
  const { items } = useProfiles()
  const {
    register,
    handleSubmit,
    setError,
    resetField,
    formState: { errors, isSubmitting },
  } = useForm<Fields>({
    resolver: zodResolver(schema),
    defaultValues: { name: profile?.name ?? "", server: profile?.server ?? "", key: "" },
  })
  const submit = handleSubmit(async (v) => {
    if (isSubmitting) return
    if (!profile && items.some((p) => p.name === v.name)) {
      setError("name", { type: "duplicate", message: t("该名称已存在，请编辑已有服务器") })
      return
    }
    try {
      const current = await Service.Login(v.name, v.server, v.key, Boolean(profile))
      resetField("key")
      acceptProfiles(current)
      toast.success(t("已保存服务器"))
      onDone?.()
    } catch (e) {
      resetField("key")
      setShow(false)
      setError("root", { message: t(errorText(e)) })
    }
  })
  return (
    <form onSubmit={submit} className="server-form" noValidate autoComplete="off">
      <div className="fields">
        <div>
          <Label htmlFor={uid + "-name"}>{t("服务器名称")}</Label>
          <Input
            id={uid + "-name"}
            placeholder="work"
            readOnly={!!profile || isSubmitting}
            spellCheck={false}
            aria-invalid={!!errors.name}
            {...register("name")}
          />
          {errors.name && (
            <small role="alert">
              {errors.name.type === "duplicate"
                ? errors.name.message
                : t("名称需为 1–80 个英文字母、数字、点、短横线或下划线")}
            </small>
          )}
        </div>
        <div>
          <Label htmlFor={uid + "-url"}>{t("服务器地址")}</Label>
          <Input
            id={uid + "-url"}
            readOnly={isSubmitting}
            type="url"
            placeholder="https://gateway.example.com"
            spellCheck={false}
            aria-invalid={!!errors.server}
            {...register("server")}
          />
          {errors.server && <small role="alert">{t("请填写 HTTPS 服务器地址，不含路径")}</small>}
        </div>
      </div>
      <div>
        <Label htmlFor={uid + "-key"}>API Key</Label>
        <div className="key-field">
          <KeyRound />
          <Input
            id={uid + "-key"}
            className="pr-10 pl-10"
            readOnly={isSubmitting}
            type={show ? "text" : "password"}
            placeholder={t("请输入 API Key")}
            autoComplete="new-password"
            spellCheck={false}
            aria-invalid={!!errors.key}
            {...register("key")}
          />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            onClick={() => setShow(!show)}
            aria-label={t(show ? "隐藏密钥" : "显示密钥")}
          >
            {show ? <EyeOff /> : <Eye />}
          </Button>
        </div>
        {errors.key && <small role="alert">{t("请填写 43 位 API Key")}</small>}
      </div>
      {errors.root && <small role="alert">{errors.root.message}</small>}
      <div className="form-footer">
        <p>{t(profile ? "重新输入密钥以验证更改。" : "来自 SubShare 控制台，保存在系统密钥库中。")}</p>
        <Button type="submit" disabled={isSubmitting}>
          {isSubmitting ? <LoaderCircle className="animate-spin" /> : null}
          {t(isSubmitting ? "连接中…" : profile ? "保存更改" : "连接并保存")}
          {!isSubmitting && <ArrowRight />}
        </Button>
      </div>
    </form>
  )
}
export function Editor() {
  const t = useT()
  const { editor, edit } = useUI()
  return (
    <Dialog
      open={editor !== undefined}
      onOpenChange={(open) => {
        if (!open) edit()
      }}
    >
      <DialogContent className="sm:max-w-[580px]">
        <DialogHeader>
          <DialogTitle>{t(editor ? "编辑服务器" : "添加服务器")}</DialogTitle>
          <DialogDescription>{t("两个客户端共享服务器列表，各自记住默认选择。")}</DialogDescription>
        </DialogHeader>
        <ServerForm profile={editor} key={editor?.name ?? "new"} onDone={() => edit()} />
      </DialogContent>
    </Dialog>
  )
}

export function ServerPicker() {
  const { current, items, enabled } = useProfiles()
  const account = useAccount()
  const select = useSelect()
  const edit = useUI((s) => s.edit)
  const t = useT()
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button className="server-picker" variant="outline" aria-label={t("选择服务器")}>
          <i className={!enabled ? "" : account.isError ? "red" : account.data ? "green" : "amber"} />
          <span className="max-w-36 truncate">{current?.name ?? t("本地模式")}</span>
          <ChevronDown className="text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64">
        <DropdownMenuLabel>{t("切换服务器")}</DropdownMenuLabel>
        <DropdownMenuItem disabled={select.isPending} onSelect={() => select.mutate("local")}>
          <HardDrive />
          {t("本地模式")}
          {!current && <Check className="ml-auto" />}
        </DropdownMenuItem>
        {items.map((p) => (
          <DropdownMenuItem
            key={p.name}
            disabled={select.isPending}
            onSelect={() => select.mutate(p.name)}
          >
            <Globe2 />
            <span className="truncate">{p.name}</span>
            {current?.name === p.name && <Check className="ml-auto" />}
          </DropdownMenuItem>
        ))}
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => edit(null)}>
          <Plus />
          {t("添加服务器")}
        </DropdownMenuItem>
        <DropdownMenuItem asChild>
          <Link to="/servers">
            <Server />
            {t("管理服务器")}
          </Link>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
export function Connect({ inline = false }: { inline?: boolean }) {
  const t = useT()
  const { items } = useProfiles()
  const select = useSelect()
  return (
    <Card className="panel connect-panel">
      <div className="section-head">
        <h2>{t(items.length ? "当前为本地模式" : "连接服务器")}</h2>
      </div>
      <p className="subtext">
        {t(
          items.length
            ? "切换到已保存的服务器，查看账户数据。"
            : "登录后可查看余额、请求记录和消费趋势。",
        )}
      </p>
      {items.length ? (
        <div className="flex flex-wrap gap-2 pt-4">
          {items.map((p) => (
            <Button
              variant="outline"
              key={p.name}
              onClick={() => select.mutate(p.name)}
              disabled={select.isPending}
              className="max-w-full"
            >
              <Globe2 />
              <span className="truncate">{p.name}</span>
              <ArrowRight />
            </Button>
          ))}
        </div>
      ) : inline ? (
        <ServerForm />
      ) : (
        <Button asChild className="mt-4 w-fit">
          <Link to="/servers">
            <Plus />
            {t("添加服务器")}
          </Link>
        </Button>
      )}
    </Card>
  )
}

export function Servers() {
  const { items, current, isPending, error, refetch } = useProfiles()
  const select = useSelect()
  const t = useT()
  const edit = useUI((s) => s.edit)
  const [target, setTarget] = useState<Profile | null>(null)
  const remove = useMutation({
    mutationFn: (name: string) => Service.Remove(name),
    onSuccess: (p) => {
      acceptProfiles(p)
      toast.success(t("已移除服务器"))
    },
  })
  if (isPending) return <Wait />
  if (error) return <Failure error={error} retry={refetch} />
  return (
    <div className="stack">
      <div className="section-head">
        <p className="subtext">{t("两个客户端共享服务器列表，各自记住默认选择。")}</p>
        {items.length > 0 && (
          <Button onClick={() => edit(null)}>
            <Plus />
            {t("添加服务器")}
          </Button>
        )}
      </div>
      {!items.length ? (
        <Connect inline />
      ) : (
        <Card className="panel divide-panel">
          {items.map((p) => (
            <div key={p.name} className="server-row">
              <span className="feature-icon">
                <Server />
              </span>
              <div className="min-w-0 flex-1">
                <h3 className="flex gap-2">
                  <span className="truncate">{p.name}</span>
                  {p.name === current?.name && (
                    <Badge className="status good">
                      <i />
                      {t("当前使用")}
                    </Badge>
                  )}
                </h3>
                <p className="subtext truncate">
                  {p.label} · {p.server}
                </p>
              </div>
              <Button
                variant="outline"
                size="sm"
                disabled={select.isPending}
                onClick={() => select.mutate(p.name === current?.name ? "local" : p.name)}
              >
                {t(p.name === current?.name ? "切换到本地" : "切换")}
              </Button>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button size="icon" aria-label={t("更多操作")} variant="ghost">
                    <MoreHorizontal />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuItem onSelect={() => edit(p)}>
                    <Pencil />
                    {t("编辑服务器")}
                  </DropdownMenuItem>
                  <DropdownMenuItem variant="destructive" onSelect={() => setTarget(p)}>
                    <Trash2 />
                    {t("移除服务器")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          ))}
        </Card>
      )}
      <AlertDialog
        open={!!target}
        onOpenChange={(open) => {
          if (!open) setTarget(null)
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className="break-all">
              {t("移除服务器")} · {target?.name}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t("会从本机的 Desktop 和 CLI 同时移除服务器和已保存的密钥。")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("取消")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                if (target) remove.mutate(target.name)
              }}
            >
              {t("移除")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
