import { useState } from "react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { CheckCircle2, ChevronRight, History, LoaderCircle, Server, Undo2 } from "lucide-react"
import { Link } from "react-router"
import { Service } from "@/bridge"
import { useT } from "@/i18n"
import { queryClient, useProfiles, useUI } from "@/lib/queries"
import type { LegacyStatus } from "@/types"
import { Failure } from "./shared"
import { Button } from "./ui/button"
import { Card } from "./ui/card"
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "./ui/alert-dialog"

const legacyKey = ["legacy-status"] as const

function useLegacyStatus() {
  return useQuery({
    queryKey: legacyKey,
    queryFn: () => Service.LegacyStatus(),
    refetchOnWindowFocus: "always",
    staleTime: 0,
  })
}

export function LegacyHint() {
  const t = useT()
  const status = useLegacyStatus()
  if (!status.data?.pending) return null
  return (
    <Link
      to="/environment"
      className="flex items-center gap-2 rounded-xl border bg-card px-4 py-3 text-sm hover:bg-muted"
    >
      <History className="size-4 text-primary" />
      <span className="flex-1">{t("检测到旧版运行状态")}</span>
      <span className="text-primary">{t("恢复本地模式")}</span>
      <ChevronRight className="size-4 text-primary" />
    </Link>
  )
}

export function LegacyRecovery() {
  const t = useT()
  const status = useLegacyStatus()
  const profiles = useProfiles()
  const edit = useUI((s) => s.edit)
  // Freeze the preview until the user confirms. A refresh while the dialog
  // is open must never authorize recovery of a different legacy selection.
  const [review, setReview] = useState<LegacyStatus | null>(null)
  const recover = useMutation({
    mutationFn: (revision: string) => Service.RecoverLocal(revision),
    onSuccess: async (result) => {
      await queryClient.cancelQueries({ queryKey: legacyKey })
      queryClient.setQueryData(legacyKey, result.status)
      setReview(null)
    },
    onError: () => {
      setReview(null)
      void status.refetch()
    },
  })
  const state = status.data
  const pending = state?.pending
  const done = recover.isSuccess && !pending
  const reconnect = state?.has_profiles && profiles.isSuccess && !profiles.items.length
  if (status.error && !review) return <Failure error={status.error} retry={status.refetch} />
  if (!pending && !done && !reconnect && !review && !recover.error) return null
  return (
    <Card className="panel gap-0 divide-y py-0">
      {(pending || done) && (
        <div className="flex flex-wrap items-center gap-4 py-4">
          <div className="flex min-w-56 flex-1 items-start gap-3">
            {done ? (
              <CheckCircle2 className="mt-0.5 size-5 shrink-0 text-emerald-600" />
            ) : (
              <History className="mt-0.5 size-5 shrink-0 text-primary" />
            )}
            <div className="min-w-0">
              <h2>
                {t(
                  done
                    ? "旧版已恢复本地模式"
                    : state?.damaged
                      ? "旧版状态文件异常"
                      : "检测到旧版运行状态",
                )}
              </h2>
              <p className="mt-1 text-[13px] leading-relaxed text-muted-foreground">
                {done
                  ? t("新版的服务器选择和登录信息保持不变。")
                  : t("可在这里备份旧版状态并恢复本地模式，无需安装旧客户端。")}
              </p>
              {done && recover.data?.archive && (
                <p className="mt-1 break-all text-xs text-muted-foreground">
                  {t("配置目录中的备份")} · <code>{recover.data.archive}</code>
                </p>
              )}
              {done && (state?.has_backup || recover.data?.marker_retired) && (
                <p className="mt-1 text-xs text-muted-foreground">
                  {t("如需重新登录，请在原生应用内完成。")}
                </p>
              )}
            </div>
          </div>
          {pending && (
            <Button
              disabled={recover.isPending}
              onClick={() => {
                recover.reset()
                setReview(state)
              }}
            >
              <Undo2 />
              {t("恢复本地模式")}
            </Button>
          )}
        </div>
      )}
      {recover.error && <Failure error={recover.error} />}
      {reconnect && (
        <div className="flex flex-wrap items-center gap-4 py-4">
          <Server className="size-5 text-muted-foreground" />
          <p className="min-w-56 flex-1 text-[13px] leading-relaxed text-muted-foreground">
            {t("旧版服务器配置已保留。需要连接时，请重新输入自己的 API Key。")}
          </p>
          <Button variant="outline" onClick={() => edit(null)}>
            {t("重新连接服务器")}
          </Button>
        </div>
      )}
      <AlertDialog
        open={!!review}
        onOpenChange={(open) => {
          if (!open && !recover.isPending) setReview(null)
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("将旧版恢复为本地模式？")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                "将先在配置目录备份旧版状态，再重置旧版选择。新版的服务器、应用路径和登录信息保持不变。",
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {review?.damaged && <p className="text-sm">{t("旧版状态无法解析，将按原样备份。")}</p>}
          {review?.has_backup && <p className="text-sm">{t("保留旧版登录备份，不会自动导入。")}</p>}
          <p className="text-sm text-muted-foreground">
            {t("若发现旧版留下的无效占位文件，将一并归档。如需重新登录，请在原生应用中操作。")}
          </p>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={recover.isPending}>{t("取消")}</AlertDialogCancel>
            <Button
              disabled={!review || recover.isPending}
              onClick={() => {
                if (review) recover.mutate(review.revision)
              }}
            >
              {recover.isPending && <LoaderCircle className="animate-spin" />}
              {t(recover.isPending ? "正在恢复" : "备份并恢复")}
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Card>
  )
}
