import { useMemo, useState } from "react"
import { format } from "date-fns"
import { useQuery } from "@tanstack/react-query"
import { Search, ArrowDownLeft, ArrowUpRight, LoaderCircle } from "lucide-react"
import { useT } from "@/i18n"
import { useBalance, useLedger, useProfiles, useRequests } from "@/lib/queries"
import { money } from "@/lib/format"
import { Service } from "@/bridge"
import { Table, TableBody, TableRow, TableCell, TableHead, TableHeader } from "./ui/table"
import { Card } from "./ui/card"
import { Input } from "./ui/input"
import { Button } from "./ui/button"
import { Badge } from "./ui/badge"
import { Failure, Empty, Pager, Wait } from "./shared"
import { Trend } from "./Trend"

export function Billing() {
  const t = useT()
  const ledger = useLedger()
  const balance = useBalance()
  const [search, setSearch] = useState("")
  const [page, setPage] = useState(0)
  const rows = ledger.entries.filter((v) =>
    (v.reason + " " + v.id + " " + v.version).toLowerCase().includes(search.toLowerCase().trim()),
  )
  const size = 10
  const pages = Math.ceil(rows.length / size)
  const index = Math.min(Math.max(0, pages - 1), page)
  const wallet = balance.data
  return (
    <div className="stack">
      {balance.error ? (
        <Failure error={balance.error} retry={balance.refetch} />
      ) : (
        <Card className="panel kpis">
          {[
            ["可用余额", wallet?.available_nanos],
            ["账户余额", wallet?.posted_nanos],
            ["预留金额", wallet?.open_holds_nanos],
          ].map(([title, amount]) => (
            <div key={title}>
              <span>{t(title!)}</span>
              <strong>{money(amount, wallet?.currency)}</strong>
            </div>
          ))}
        </Card>
      )}
      <Card className="panel list-card">
        <div className="section-head">
          <h2>{t("账单明细")}</h2>
          <div className="search">
            <Search />
            <Input
              className="pl-9"
              value={search}
              placeholder={t("搜索流水")}
              aria-label={t("搜索流水")}
              onChange={(e) => {
                setSearch(e.target.value)
                setPage(0)
              }}
            />
          </div>
        </div>
        {ledger.isPending ? (
          <Wait />
        ) : ledger.isError && !ledger.data ? (
          <Failure error={ledger.error} retry={ledger.refetch} />
        ) : !rows.length ? (
          <Empty title={t(search ? "没有匹配的记录" : "暂无账单流水")} />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                {["时间", "原因", "金额变动", "变动后余额", "版本"].map((key) => (
                  <TableHead key={key}>{t(key)}</TableHead>
                ))}
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.slice(index * size, (index + 1) * size).map((v) => (
                <TableRow key={v.id}>
                  <TableCell>
                    <span className="whitespace-nowrap">
                      {format(v.created_at * 1000, "yyyy-MM-dd HH:mm")}
                    </span>
                  </TableCell>
                  <TableCell>
                    <span className="block max-w-[16vw] truncate" title={v.reason}>
                      {v.reason}
                    </span>
                  </TableCell>
                  <TableCell>
                    <span className={v.delta_nanos.startsWith("-") ? "debit" : "credit"}>
                      {v.delta_nanos.startsWith("-") ? <ArrowUpRight /> : <ArrowDownLeft />}
                      {money(v.delta_nanos, v.currency, true)}
                    </span>
                  </TableCell>
                  <TableCell>{money(v.after_nanos, v.currency)}</TableCell>
                  <TableCell className="text-muted-foreground">#{v.version}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
        {rows.length > 0 && <Pager page={index} total={pages} count={rows.length} onChange={setPage} />}
        {ledger.isFetchNextPageError && <Failure error={ledger.error} />}
        {ledger.hasNextPage && (
          <Button
            variant="outline"
            className="mb-4 self-center"
            disabled={ledger.isFetchingNextPage}
            onClick={() => ledger.fetchNextPage()}
          >
            {ledger.isFetchingNextPage && <LoaderCircle className="animate-spin" />}
            {t("加载更多流水")}
          </Button>
        )}
      </Card>
    </div>
  )
}
export function Usage() {
  const t = useT()
  const requests = useRequests()
  const { revision, enabled } = useProfiles()
  const models = useQuery({
    queryKey: ["remote", revision, "models"],
    enabled,
    queryFn: () => Service.Models(revision),
  })
  const pool = useQuery({
    queryKey: ["remote", revision, "pool"],
    enabled,
    queryFn: () => Service.Pool(revision),
  })
  const counts = useMemo(() => {
    const c = new Map<string, number>()
    for (const item of requests.data?.attempts ?? []) {
      const name = item.model || t("未指定模型")
      c.set(name, (c.get(name) ?? 0) + 1)
    }
    return Array.from(c.entries()).sort((a, b) => b[1] - a[1])
  }, [requests.data, t])
  const total = requests.data?.attempts?.length ?? 0
  return (
    <div className="stack">
      <Trend />
      <div className="two-col">
        <Card className="panel">
          <h2>{t("模型分布")}</h2>
          <p className="subtext mt-1">{t("按最近 100 条请求统计")}</p>
          {requests.isPending ? (
            <Wait />
          ) : requests.error ? (
            <Failure error={requests.error} retry={requests.refetch} />
          ) : !total ? (
            <Empty title={t("暂无请求记录")} />
          ) : (
            <div className="distribution">
              {counts.map(([name, n]) => (
                <div key={name}>
                  <div>
                    <span className="truncate" title={name}>
                      {name}
                    </span>
                    <strong>{n}</strong>
                  </div>
                  <div className="meter">
                    <span style={{ width: (100 * n) / total + "%" }} />
                  </div>
                </div>
              ))}
            </div>
          )}
        </Card>
        <Card className="panel">
          <div className="section-head">
            <h2>{t("模型目录")}</h2>
            <Badge variant="secondary">{models.data?.models?.length ?? "—"}</Badge>
          </div>
          {models.error ? (
            <Failure error={models.error} retry={models.refetch} />
          ) : models.isPending ? (
            <Wait />
          ) : !models.data?.models?.length ? (
            <Empty title={t("服务端暂未提供模型目录")} />
          ) : (
            <div className="catalog">
              {models.data.models.map((v) => (
                <Badge key={v} variant="outline">
                  {v}
                </Badge>
              ))}
            </div>
          )}
          {pool.error ? (
            <Failure error={pool.error} retry={pool.refetch} />
          ) : (
            <div className="section-head mt-auto border-t pt-4">
              <span className="subtext">{t("服务池可用数")}</span>
              <strong>{pool.data?.available_credentials ?? "—"}</strong>
            </div>
          )}
        </Card>
      </div>
    </div>
  )
}
