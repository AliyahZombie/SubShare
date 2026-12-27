import { useMemo } from 'react';
import {
  Activity,
  ArrowRight,
  CheckCircle2,
  KeyRound,
  Lock,
  Server,
  TrendingDown,
  Users,
  Wallet,
} from 'lucide-react';
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import {
  formatNanosFixed,
  formatSignedNanosFixed,
  formatUtcTime,
  type ConsoleState,
} from '../api';
import { useI18n } from '../i18n';

interface OverviewPanelProps {
  state: ConsoleState;
  onNavigate: (tab: string) => void;
}

export function OverviewPanel({ state, onNavigate }: OverviewPanelProps) {
  const { locale } = useI18n();
  const zh = locale === 'zh';
  const isRoot = state.user?.role === 'root';
  const bal = state.balance;
  const currency = bal?.currency ?? 'CNY';
  const attempts = state.attempts ?? [];
  const ledger = state.ledger ?? [];
  const credentials = state.credentials ?? [];
  const users = state.users ?? [];

  const stats = useMemo(() => {
    const totalAttempts = attempts.length;
    const succeeded = attempts.filter((a) => a.state === 'succeeded' || a.state === 'completed').length;
    const failed = attempts.filter((a) => a.state === 'failed' || a.state === 'error').length;
    const successRate = totalAttempts > 0 ? Math.round((succeeded / totalAttempts) * 100) : 100;

    // Spend trend from ledger grouped by date (last 14 days present in ledger)
    const byDay = new Map<string, { date: string; spend: number; topup: number }>();
    for (const entry of ledger) {
      if (!entry.created_at) continue;
      const d = new Date(entry.created_at * 1000).toISOString().slice(5, 10);
      const cur = byDay.get(d) ?? { date: d, spend: 0, topup: 0 };
      const val = Number(entry.delta_nanos) / 1e9;
      if (val < 0) cur.spend += Math.abs(val);
      else cur.topup += val;
      byDay.set(d, cur);
    }
    const trend = Array.from(byDay.values())
      .sort((a, b) => a.date.localeCompare(b.date))
      .slice(-14)
      .map((x) => ({
        date: x.date,
        spend: Number(x.spend.toFixed(4)),
        topup: Number(x.topup.toFixed(4)),
      }));

    // Top models from attempts
    const modelMap = new Map<string, number>();
    for (const a of attempts) {
      const m = a.model || (zh ? '未知模型' : 'unknown');
      modelMap.set(m, (modelMap.get(m) ?? 0) + 1);
    }
    const topModels = Array.from(modelMap.entries())
      .map(([model, count]) => ({
        model: model.length > 22 ? `${model.slice(0, 20)}…` : model,
        fullModel: model,
        count,
      }))
      .sort((a, b) => b.count - a.count)
      .slice(0, 6);

    const activeCreds = credentials.filter((c) => c.status === 'active').length;
    const totalCreds = credentials.filter((c) => c.status !== 'revoked').length;

    return {
      totalAttempts,
      succeeded,
      failed,
      successRate,
      trend,
      topModels,
      activeCreds,
      totalCreds,
    };
  }, [attempts, ledger, credentials, zh]);

  return (
    <div className="space-y-6">
      {/* KPI Cards Grid (New API style) */}
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-muted-foreground">
              {zh ? '可用余额' : 'Available Balance'}
            </CardTitle>
            <Wallet className="size-4 text-primary" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold tracking-tight">
              {formatNanosFixed(bal?.available_nanos, currency, 2)}
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              {zh ? '已入账：' : 'Posted: '}
              {formatNanosFixed(bal?.posted_nanos, currency, 2)}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-muted-foreground">
              {zh ? '预占冻结' : 'Open Holds'}
            </CardTitle>
            <Lock className="size-4 text-warning" />
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold tracking-tight">
              {formatNanosFixed(bal?.open_holds_nanos, currency, 2)}
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              {zh ? '推理请求进行中的实时预扣' : 'Reserved for in-flight inference'}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-muted-foreground">
              {zh ? '在线账号池' : 'Online Pool'}
            </CardTitle>
            <Server className="size-4 text-success" />
          </CardHeader>
          <CardContent>
            <div className="flex items-baseline gap-2">
              <span className="text-2xl font-bold tracking-tight">{state.pool ?? 0}</span>
              {isRoot && (
                <span className="text-xs text-muted-foreground">
                  / {stats.totalCreds} {zh ? '总账号' : 'total'}
                </span>
              )}
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              {zh ? '当前可调度匿名上游凭证' : 'Healthy upstream credentials ready'}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2">
            <CardTitle className="text-xs font-medium text-muted-foreground">
              {zh ? '近期请求成功率' : 'Recent Success Rate'}
            </CardTitle>
            <CheckCircle2 className="size-4 text-success" />
          </CardHeader>
          <CardContent>
            <div className="flex items-baseline gap-2">
              <span className="text-2xl font-bold tracking-tight">{stats.successRate}%</span>
              <span className="text-xs text-muted-foreground">
                ({stats.succeeded}/{stats.totalAttempts})
              </span>
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              {isRoot
                ? zh
                  ? `平台注册用户：${users.length}`
                  : `Registered users: ${users.length}`
                : zh
                  ? `最近 ${stats.totalAttempts} 次调用统计`
                  : `Based on last ${stats.totalAttempts} requests`}
            </p>
          </CardContent>
        </Card>
      </div>

      {/* Charts Row (New API Analytics) */}
      <div className="grid gap-4 lg:grid-cols-7">
        <Card className="lg:col-span-4">
          <CardHeader className="pb-2">
            <div className="flex items-center justify-between">
              <div>
                <CardTitle className="text-base">
                  {zh ? '消费与入账趋势' : 'Spending & Top-up Trend'}
                </CardTitle>
                <CardDescription>
                  {zh ? `基于最近账本记录按日聚合 (${currency})` : `Daily aggregation from recent ledger (${currency})`}
                </CardDescription>
              </div>
              <TrendingDown className="size-4 text-muted-foreground" />
            </div>
          </CardHeader>
          <CardContent className="pt-2">
            {stats.trend.length === 0 ? (
              <div className="flex h-56 items-center justify-center text-sm text-muted-foreground">
                {zh ? '暂无账本趋势数据' : 'No ledger trend data yet'}
              </div>
            ) : (
              <div className="h-56 w-full">
                <ResponsiveContainer width="100%" height="100%">
                  <AreaChart data={stats.trend} margin={{ top: 8, right: 8, left: -16, bottom: 0 }}>
                    <defs>
                      <linearGradient id="spendGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="var(--primary)" stopOpacity={0.28} />
                        <stop offset="95%" stopColor="var(--primary)" stopOpacity={0.02} />
                      </linearGradient>
                    </defs>
                    <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" vertical={false} />
                    <XAxis dataKey="date" tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }} axisLine={false} tickLine={false} />
                    <YAxis tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }} axisLine={false} tickLine={false} />
                    <Tooltip
                      contentStyle={{
                        backgroundColor: 'var(--card)',
                        borderColor: 'var(--border)',
                        borderRadius: '8px',
                        fontSize: '12px',
                      }}
                    />
                    <Area
                      type="monotone"
                      dataKey="spend"
                      name={zh ? '消费' : 'Spend'}
                      stroke="var(--primary)"
                      strokeWidth={2}
                      fill="url(#spendGrad)"
                    />
                  </AreaChart>
                </ResponsiveContainer>
              </div>
            )}
          </CardContent>
        </Card>

        <Card className="lg:col-span-3">
          <CardHeader className="pb-2">
            <div className="flex items-center justify-between">
              <div>
                <CardTitle className="text-base">
                  {zh ? '模型调用分布' : 'Model Usage Distribution'}
                </CardTitle>
                <CardDescription>
                  {zh ? '按近期请求次数排序 Top 6' : 'Top 6 models by recent requests'}
                </CardDescription>
              </div>
              <Activity className="size-4 text-muted-foreground" />
            </div>
          </CardHeader>
          <CardContent className="pt-2">
            {stats.topModels.length === 0 ? (
              <div className="flex h-56 items-center justify-center text-sm text-muted-foreground">
                {zh ? '暂无模型调用数据' : 'No model usage data yet'}
              </div>
            ) : (
              <div className="h-56 w-full">
                <ResponsiveContainer width="100%" height="100%">
                  <BarChart
                    data={stats.topModels}
                    layout="vertical"
                    margin={{ top: 4, right: 16, left: 8, bottom: 0 }}
                  >
                    <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" horizontal={false} />
                    <XAxis type="number" allowDecimals={false} tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }} axisLine={false} tickLine={false} />
                    <YAxis
                      type="category"
                      dataKey="model"
                      width={110}
                      tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                      axisLine={false}
                      tickLine={false}
                    />
                    <Tooltip
                      contentStyle={{
                        backgroundColor: 'var(--card)',
                        borderColor: 'var(--border)',
                        borderRadius: '8px',
                        fontSize: '12px',
                      }}
                    />
                    <Bar dataKey="count" name={zh ? '请求数' : 'Requests'} fill="var(--primary)" radius={[0, 4, 4, 0]} barSize={18} />
                  </BarChart>
                </ResponsiveContainer>
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      {/* Quick Shortcuts + Recent Ledger */}
      <div className="grid gap-4 lg:grid-cols-7">
        <Card className="lg:col-span-3">
          <CardHeader className="pb-3">
            <CardTitle className="text-base">{zh ? '快捷入口' : 'Quick Actions'}</CardTitle>
            <CardDescription>
              {zh ? '常用控制台功能一键直达' : 'Jump directly to common console tasks'}
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-2 sm:grid-cols-2 lg:grid-cols-1">
            <Button
              variant="outline"
              className="h-auto justify-between px-3.5 py-2.5"
              onClick={() => onNavigate('keys')}
            >
              <span className="flex items-center gap-2.5">
                <KeyRound className="size-4 text-primary" />
                <span>{zh ? '创建或管理 API 令牌' : 'Manage API Tokens'}</span>
              </span>
              <ArrowRight className="size-4 text-muted-foreground" />
            </Button>
            <Button
              variant="outline"
              className="h-auto justify-between px-3.5 py-2.5"
              onClick={() => onNavigate('requests')}
            >
              <span className="flex items-center gap-2.5">
                <Activity className="size-4 text-primary" />
                <span>{zh ? '查看实时调用日志与账单' : 'Inspect Usage Logs & Bills'}</span>
              </span>
              <ArrowRight className="size-4 text-muted-foreground" />
            </Button>
            {isRoot && (
              <>
                <Button
                  variant="outline"
                  className="h-auto justify-between px-3.5 py-2.5"
                  onClick={() => onNavigate('credentials')}
                >
                  <span className="flex items-center gap-2.5">
                    <Server className="size-4 text-primary" />
                    <span>{zh ? '账号池调度与配额监控' : 'Accounts Pool & Quota'}</span>
                  </span>
                  <ArrowRight className="size-4 text-muted-foreground" />
                </Button>
                <Button
                  variant="outline"
                  className="h-auto justify-between px-3.5 py-2.5"
                  onClick={() => onNavigate('users')}
                >
                  <span className="flex items-center gap-2.5">
                    <Users className="size-4 text-primary" />
                    <span>{zh ? '用户管理与余额充值' : 'Users & Balance Top-up'}</span>
                  </span>
                  <ArrowRight className="size-4 text-muted-foreground" />
                </Button>
              </>
            )}
          </CardContent>
        </Card>

        <Card className="lg:col-span-4">
          <CardHeader className="flex flex-row items-center justify-between pb-3">
            <div>
              <CardTitle className="text-base">{zh ? '最近账本变动' : 'Recent Ledger Activity'}</CardTitle>
              <CardDescription>{zh ? '最新 6 条钱包入账与扣费记录' : 'Latest 6 balance adjustments and charges'}</CardDescription>
            </div>
            <Button variant="ghost" size="sm" onClick={() => onNavigate('ledger')} className="text-xs">
              {zh ? '查看全部' : 'View all'}
              <ArrowRight className="size-3.5" />
            </Button>
          </CardHeader>
          <CardContent>
            {ledger.length === 0 ? (
              <p className="py-8 text-center text-sm text-muted-foreground">
                {zh ? '暂无账本记录' : 'No ledger entries yet'}
              </p>
            ) : (
              <div className="divide-y divide-border">
                {ledger.slice(0, 6).map((item) => {
                  const negative = item.delta_nanos.startsWith('-');
                  return (
                    <div key={item.id} className="flex items-center justify-between gap-3 py-2.5">
                      <div className="min-w-0">
                        <p className="truncate text-sm font-medium">{item.reason || '—'}</p>
                        <p className="text-xs text-muted-foreground">{formatUtcTime(item.created_at)}</p>
                      </div>
                      <div className="shrink-0 text-right">
                        <Badge variant={negative ? 'secondary' : 'success'} className="font-mono text-xs">
                          {formatSignedNanosFixed(item.delta_nanos, item.currency, 2)}
                        </Badge>
                        <p className="mt-0.5 font-mono text-[11px] text-muted-foreground">
                          {formatNanosFixed(item.after_nanos, item.currency, 2)}
                        </p>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
