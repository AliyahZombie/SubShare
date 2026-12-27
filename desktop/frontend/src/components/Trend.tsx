import { useEffect, useState } from "react"
import { AreaChart, Area, XAxis, YAxis, CartesianGrid, ResponsiveContainer, Tooltip } from "recharts"
import { useT } from "@/i18n"
import { useBalance, useLedger } from "@/lib/queries"
import { money, spending } from "@/lib/format"
import { Card } from "./ui/card"
import { Button } from "./ui/button"
import { Tabs, TabsList, TabsTrigger } from "./ui/tabs"
import { Failure, Wait } from "./shared"

export function Trend({ compact = false }: { compact?: boolean }) {
  const t = useT()
  const [days, setDays] = useState("7")
  const ledger = useLedger()
  const wallet = useBalance()
  const { series, total, firstDate } = spending(ledger.entries, Number(days))
  const partial = !!ledger.hasNextPage && (ledger.entries.at(-1)?.created_at ?? Infinity) >= firstDate
  // Bound automatic history loading. Large ledgers can still be paged manually.
  const pageCount = ledger.data?.pages.length ?? 0
  const { fetchNextPage, isFetching, isError } = ledger
  useEffect(() => {
    if (partial && !isFetching && !isError && pageCount < 5) void fetchNextPage({ cancelRefetch: false })
  }, [partial, isFetching, isError, pageCount, fetchNextPage])
  const currency = wallet.data?.currency ?? ledger.entries.at(0)?.currency
  const activity = series.some((p) => p.total !== 0n)
  return (
    <Card className="panel trend">
      <div className="section-head">
        <h2>{t("消费趋势")}</h2>
        <Tabs value={days} onValueChange={setDays}>
          <TabsList>
            <TabsTrigger value="7">{t("近 7 天")}</TabsTrigger>
            <TabsTrigger value="30">{t("近 30 天")}</TabsTrigger>
          </TabsList>
        </Tabs>
      </div>
      {ledger.error ? (
        <Failure error={ledger.error} retry={ledger.refetch} />
      ) : ledger.isPending ? (
        <Wait />
      ) : (
        <>
          <div className="summary-line">
            <strong>{money(total, currency)}</strong>
            <span>
              {t(
                partial
                  ? "仅统计已加载的账单记录"
                  : activity
                    ? "按本机时间统计账单净支出"
                    : "没有消费记录",
              )}
            </span>
            {partial && (
              <Button
                variant="outline"
                size="sm"
                onClick={() => ledger.fetchNextPage()}
                disabled={ledger.isFetching}
              >
                {t("加载更多流水")}
              </Button>
            )}
          </div>
          <div className="chart" style={{ height: compact ? 135 : 215 }}>
            <ResponsiveContainer width="100%" height="100%">
              <AreaChart data={series} margin={{ left: 0, top: 10, bottom: 0, right: 10 }}>
                <defs>
                  <linearGradient id="spend" x1="0" x2="0" y1="0" y2="1">
                    <stop offset="0%" stopColor="var(--primary)" stopOpacity=".28" />
                    <stop offset="100%" stopColor="var(--primary)" stopOpacity="0" />
                  </linearGradient>
                </defs>
                <CartesianGrid stroke="var(--border)" strokeDasharray="4 4" vertical={false} />
                <XAxis
                  dataKey="label"
                  tick={{ fontSize: 11, fill: "var(--muted-foreground)" }}
                  tickLine={false}
                  axisLine={false}
                  minTickGap={24}
                  tickMargin={10}
                  interval="preserveStartEnd"
                />
                <YAxis
                  width={48}
                  tick={{ fontSize: 11, fill: "var(--muted-foreground)" }}
                  tickLine={false}
                  axisLine={false}
                  tickCount={4}
                />
                <Tooltip
                  cursor={{ stroke: "var(--primary)", strokeDasharray: "4 4" }}
                  content={({ active, payload }) => {
                    const d = payload?.[0]?.payload as (typeof series)[number] | undefined
                    return active && d ? (
                      <div className="chart-tip">
                        {d.date}
                        <b>{money(d.total, currency)}</b>
                      </div>
                    ) : null
                  }}
                />
                <Area
                  dataKey="value"
                  type="monotone"
                  stroke="var(--primary)"
                  strokeWidth={2.5}
                  fill="url(#spend)"
                  activeDot={{ r: 4 }}
                  isAnimationActive={false}
                />
              </AreaChart>
            </ResponsiveContainer>
          </div>
        </>
      )}
    </Card>
  )
}
