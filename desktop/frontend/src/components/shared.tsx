import type { ReactNode } from "react"
import { AlertCircle, ChevronLeft, ChevronRight, Inbox, RefreshCw } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Skeleton } from "@/components/ui/skeleton"
import { Tooltip, TooltipTrigger, TooltipContent } from "@/components/ui/tooltip"
import { useT } from "@/i18n"
import { errorText, states } from "@/lib/format"
import { cn } from "@/lib/utils"

export function Tip({ text, children }: { text: string; children: ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent>{text}</TooltipContent>
    </Tooltip>
  )
}
export function Empty({
  title,
  icon = <Inbox />,
  children,
}: {
  title: string
  icon?: ReactNode
  children?: ReactNode
}) {
  return (
    <div className="empty">
      {icon}
      <span>{title}</span>
      {children}
    </div>
  )
}
export function Failure({ error, retry }: { error: unknown; retry?: () => unknown }) {
  const t = useT()
  return (
    <div role="alert" className="notice error">
      <AlertCircle />
      <span className="flex-1 break-all">{t(errorText(error))}</span>
      {retry && (
        <Button size="sm" variant="outline" onClick={() => retry()}>
          <RefreshCw />
          {t("重试")}
        </Button>
      )}
    </div>
  )
}
export function Wait() {
  return (
    <div role="status" aria-label="Loading" className="grid gap-3 p-4">
      {[1, 2, 3].map((i) => (
        <Skeleton key={i} className="h-9 w-full" />
      ))}
    </div>
  )
}
export function Status({ state }: { state: string }) {
  const t = useT()
  return (
    <Badge
      variant="secondary"
      className={cn(
        "status",
        state === "completed"
          ? "good"
          : state === "failed"
            ? "bad"
            : ["prepared", "streaming", "dispatching"].includes(state)
              ? "busy"
              : "",
      )}
    >
      <i />
      {t(states[state] ?? state)}
    </Badge>
  )
}
export function Row({ title, value }: { title: string; value: ReactNode }) {
  return (
    <div className="row">
      <span>{title}</span>
      <span>{value}</span>
    </div>
  )
}
export function Pager({
  count,
  page,
  total,
  onChange,
}: {
  count: number
  page: number
  total: number
  onChange: (n: number) => void
}) {
  const t = useT()
  return (
    <div className="pager">
      <span>
        {count} {t("条记录")}
      </span>
      <div className="inline-flex items-center gap-2">
        <Button
          variant="outline"
          size="icon-sm"
          disabled={!page}
          aria-label={t("上一页")}
          onClick={() => onChange(page - 1)}
        >
          <ChevronLeft />
        </Button>
        <span>
          {page + 1} / {Math.max(1, total)}
        </span>
        <Button
          variant="outline"
          size="icon-sm"
          disabled={page + 1 >= total}
          aria-label={t("下一页")}
          onClick={() => onChange(page + 1)}
        >
          <ChevronRight />
        </Button>
      </div>
    </div>
  )
}
