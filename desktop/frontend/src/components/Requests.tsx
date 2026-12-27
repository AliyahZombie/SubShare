import { useState } from "react"
import { Link } from "react-router"
import { useMutation, useQuery } from "@tanstack/react-query"
import {
  createColumnHelper,
  flexRender,
  getCoreRowModel,
  getPaginationRowModel,
  useReactTable,
} from "@tanstack/react-table"
import { ArrowRight, ChevronRight, Search, X } from "lucide-react"
import { toast } from "sonner"
import { Service } from "@/bridge"
import { useT } from "@/i18n"
import type { Attempt } from "@/types"
import { isActive, byteSize, states, money } from "@/lib/format"
import { useUI, useAccount, useProfiles, useRequests, queryClient } from "@/lib/queries"
import { Button } from "./ui/button"
import { Card } from "./ui/card"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "./ui/dialog"
import { Table, TableHeader, TableBody, TableRow, TableHead, TableCell } from "./ui/table"
import { Select, SelectTrigger, SelectContent, SelectItem, SelectValue } from "./ui/select"
import { Input } from "./ui/input"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogDescription,
  AlertDialogTrigger,
} from "./ui/alert-dialog"
import { Empty, Failure, Status, Wait, Row, Pager } from "./shared"

function BillContent({ id, revision }: { id: string; revision: string }) {
  const t = useT()
  const q = useQuery({
    queryKey: ["remote", revision, "bill", id],
    queryFn: () => Service.Bill(revision, id),
  })
  if (q.isPending) return <Wait />
  if (q.error) return <Failure error={q.error} retry={q.refetch} />
  const r = q.data.reservation
  const currency = r.snapshot.currency
  const items = q.data.settlements ?? []
  return (
    <>
      <div className="recap">
        <div>
          <span>{t("预留金额")}</span>
          <strong>{money(r.hold_nanos, currency)}</strong>
        </div>
        <div>
          <span>{t("实际扣款")}</span>
          <strong>{money(r.charge_nanos, currency)}</strong>
        </div>
      </div>
      <Row title={t("结算阶段")} value={r.phase} />
      <h3 className="mt-4">
        {t("结算记录")} · {items.length}
      </h3>
      {!items.length && <p className="subtext mt-2">{t("暂无结算记录")}</p>}
      {items.map((item) => (
        <div className="settlement" key={item.revision}>
          <div className="section-head">
            <span>
              #{item.revision} · {item.source} / {item.completeness}
            </span>
            <strong>{money(item.charge_nanos, currency)}</strong>
          </div>
          <div className="token-counts">
            <span>
              {t("输入")} <b>{item.usage.input ?? "—"}</b>
            </span>
            <span>
              {t("输出")} <b>{item.usage.output ?? "—"}</b>
            </span>
            <span>
              {t("缓存读取")} <b>{item.usage.cache_read ?? "—"}</b>
            </span>
            <span>
              {t("总计")} <b>{item.usage.total ?? "—"}</b>
            </span>
          </div>
        </div>
      ))}
    </>
  )
}

export function RequestDialog() {
  const id = useUI((s) => s.billID)
  const { revision, enabled } = useProfiles()
  const from = useUI((s) => s.billRevision)
  const account = useAccount()
  if (!id || !enabled || from !== revision || account.isError) return null
  return <OpenRequest id={id} revision={revision} />
}
function OpenRequest({ id, revision }: { id: string; revision: string }) {
  const showBill = useUI((s) => s.showBill)
  const { data } = useRequests(false)
  const item = data?.attempts?.find((a) => a.id === id)
  const t = useT()
  const cancel = useMutation({
    mutationFn: () => Service.Cancel(revision, id),
    onSuccess: () => {
      toast.success(t("已提交取消申请"))
      void queryClient.invalidateQueries({ queryKey: ["remote", revision] })
    },
  })
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) showBill("")
      }}
    >
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-[540px]">
        <DialogHeader>
          <DialogTitle>{t("请求详情")}</DialogTitle>
          <DialogDescription className="select-text break-all font-mono text-xs">{id}</DialogDescription>
        </DialogHeader>
        {item && (
          <div>
            <Row title={t("模型")} value={item.model || "—"} />
            <Row title={t("状态")} value={<Status state={item.state} />} />
            <Row title={t("计量")} value={item.metering_state || "—"} />
            <Row title={t("响应大小")} value={byteSize(item.bytes_received)} />
            <Row title={t("路由")} value={item.route} />
            {item.error_code && <p className="notice error mt-3">{item.error_code}</p>}
            {isActive(item) && (
              <AlertDialog>
                <AlertDialogTrigger asChild>
                  <Button
                    size="sm"
                    className="mt-3"
                    variant="destructive"
                    disabled={cancel.isPending || cancel.isSuccess}
                  >
                    {t("取消请求")}
                  </Button>
                </AlertDialogTrigger>
                <AlertDialogContent>
                  <AlertDialogHeader>
                    <AlertDialogTitle>{t("确认取消这条正在处理的请求？")}</AlertDialogTitle>
                    <AlertDialogDescription className="break-all">
                      {item.model} · {id}
                    </AlertDialogDescription>
                  </AlertDialogHeader>
                  <AlertDialogFooter>
                    <AlertDialogCancel>{t("关闭")}</AlertDialogCancel>
                    <AlertDialogAction variant="destructive" onClick={() => cancel.mutate()}>
                      {t("取消请求")}
                    </AlertDialogAction>
                  </AlertDialogFooter>
                </AlertDialogContent>
              </AlertDialog>
            )}
          </div>
        )}
        <div>
          <h3>{t("请求账单")}</h3>
          <BillContent id={id} revision={revision} />
        </div>
      </DialogContent>
    </Dialog>
  )
}

const column = createColumnHelper<Attempt>()
export function RequestList({ compact = false }: { compact?: boolean }) {
  const t = useT()
  const q = useRequests()
  const { revision } = useProfiles()
  const [filter, setFilter] = useState("all")
  const [search, setSearch] = useState("")
  const [page, setPage] = useState(0)
  const showBill = useUI((s) => s.showBill)
  const items = q.data?.attempts ?? []
  const rows = compact
    ? items.slice(0, 4)
    : items.filter(
        (r) =>
          (filter === "all" || r.state === filter) &&
          (r.model + " " + r.id).toLowerCase().includes(search.toLowerCase().trim()),
      )
  const size = 10
  const last = Math.max(0, Math.ceil(rows.length / size) - 1)
  const index = Math.min(page, last)
  const cols = [
    column.accessor("model", {
      header: t("模型"),
      cell: ({ row }) => (
        <div className="model-name">
          <span>{row.original.model || t("未指定模型")}</span>
          <code>
            {row.original.id.slice(0, 14)}
            {row.original.id.length > 14 ? "…" : ""}
          </code>
        </div>
      ),
    }),
    column.accessor("state", { header: t("状态"), cell: (info) => <Status state={info.getValue()} /> }),
    column.accessor("metering_state", {
      header: t("计量"),
      cell: (info) => <span className="text-muted-foreground">{info.getValue() || "—"}</span>,
    }),
    column.accessor("bytes_received", {
      header: t("响应大小"),
      cell: (info) => byteSize(info.getValue()),
    }),
    column.display({
      id: "details",
      header: "",
      cell: ({ row }) => (
        <Button
          variant="ghost"
          className="detail-btn"
          size="sm"
          aria-label={t("请求详情") + " " + row.original.id}
          onClick={() => showBill(row.original.id, revision)}
        >
          {t("详情")}
          <ChevronRight />
        </Button>
      ),
    }),
  ]
  const table = useReactTable({
    data: rows,
    columns: cols,
    getCoreRowModel: getCoreRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
    getRowId: (r) => r.id,
    state: { pagination: { pageIndex: index, pageSize: size } },
    autoResetPageIndex: false,
  })
  if (q.isPending) return <Wait />
  if (q.error) return <Failure error={q.error} retry={q.refetch} />
  return (
    <Card className="panel list-card">
      <div className="section-head">
        <h2>{t("最近请求")}</h2>
        {compact ? (
          <Button variant="ghost" size="sm" asChild>
            <Link to="/requests">
              {t("查看全部")}
              <ArrowRight />
            </Link>
          </Button>
        ) : (
          <div className="filters">
            <div className="search">
              <Search />
              <Input
                className="pl-9"
                value={search}
                placeholder={t("搜索模型或请求 ID")}
                aria-label={t("搜索模型或请求 ID")}
                onChange={(e) => {
                  setSearch(e.target.value)
                  setPage(0)
                }}
              />
              {search && (
                <button
                  aria-label={t("重置筛选")}
                  onClick={() => {
                    setSearch("")
                    setPage(0)
                  }}
                >
                  <X />
                </button>
              )}
            </div>
            <Select
              value={filter}
              onValueChange={(v) => {
                setFilter(v)
                setPage(0)
              }}
            >
              <SelectTrigger aria-label={t("状态")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{t("全部状态")}</SelectItem>
                {Object.entries(states).map(([state, label]) => (
                  <SelectItem key={state} value={state}>
                    {t(label)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        )}
      </div>
      {rows.length === 0 ? (
        <Empty title={t(items.length ? "没有匹配的记录" : "暂无请求记录")}>
          {items.length > 0 && (
            <Button
              variant="outline"
              onClick={() => {
                setSearch("")
                setFilter("all")
                setPage(0)
              }}
            >
              {t("重置筛选")}
            </Button>
          )}
        </Empty>
      ) : (
        <Table>
          <TableHeader>
            {table.getHeaderGroups().map((group) => (
              <TableRow key={group.id}>
                {group.headers.map((h) => (
                  <TableHead key={h.id}>
                    {flexRender(h.column.columnDef.header, h.getContext())}
                  </TableHead>
                ))}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {table.getRowModel().rows.map((row) => (
              <TableRow key={row.id}>
                {row.getVisibleCells().map((cell) => (
                  <TableCell key={cell.id}>
                    {flexRender(cell.column.columnDef.cell, cell.getContext())}
                  </TableCell>
                ))}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {!compact && rows.length > 0 && (
        <Pager page={index} total={last + 1} count={rows.length} onChange={setPage} />
      )}
    </Card>
  )
}
