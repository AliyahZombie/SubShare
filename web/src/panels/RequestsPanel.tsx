import { useMemo, useState } from 'react';
import { Activity, Loader2, Receipt, Search, XCircle } from 'lucide-react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  api,
  ApiError,
  formatNanosFixed,
  formatUtcTime,
  type AttemptBillResponse,
  type GatewayAttempt,
} from '../api';
import { useI18n } from '../i18n';

interface RequestsPanelProps {
  attempts: GatewayAttempt[];
  isRoot: boolean;
  csrf: string;
  onRefresh: () => Promise<void>;
}

const CANCELLABLE = new Set(['running', 'streaming', 'pending', 'in_progress', 'reserved']);

function stateBadgeVariant(state: string): 'success' | 'destructive' | 'warning' | 'info' | 'secondary' {
  if (state === 'succeeded' || state === 'completed') return 'success';
  if (state === 'failed' || state === 'error') return 'destructive';
  if (state === 'cancelled' || state === 'canceled') return 'warning';
  if (CANCELLABLE.has(state)) return 'info';
  return 'secondary';
}

function formatBytes(bytes: number): string {
  if (!bytes) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export function RequestsPanel({ attempts, isRoot, csrf, onRefresh }: RequestsPanelProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const [search, setSearch] = useState('');
  const [stateFilter, setStateFilter] = useState('all');
  const [modelFilter, setModelFilter] = useState('all');
  const [cancellingId, setCancellingId] = useState<string | null>(null);

  // Bill detail dialog
  const [billAttempt, setBillAttempt] = useState<GatewayAttempt | null>(null);
  const [billData, setBillData] = useState<AttemptBillResponse | null>(null);
  const [billLoading, setBillLoading] = useState(false);

  const uniqueModels = useMemo(() => {
    const s = new Set<string>();
    for (const a of attempts) {
      if (a.model) s.add(a.model);
    }
    return Array.from(s).sort();
  }, [attempts]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return attempts.filter((a) => {
      if (stateFilter !== 'all' && a.state !== stateFilter) return false;
      if (modelFilter !== 'all' && (a.model || '') !== modelFilter) return false;
      if (q) {
        const hay = `${a.id} ${a.model ?? ''} ${a.route} ${a.error_code} ${a.user_id ?? ''} ${a.credential_id}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [attempts, search, stateFilter, modelFilter]);

  const summary = useMemo(() => {
    let ok = 0;
    let err = 0;
    let bytes = 0;
    for (const a of filtered) {
      if (a.state === 'succeeded' || a.state === 'completed') ok++;
      if (a.state === 'failed' || a.state === 'error') err++;
      bytes += a.bytes_received || 0;
    }
    return { total: filtered.length, ok, err, bytes };
  }, [filtered]);

  async function handleCancel(id: string) {
    setCancellingId(id);
    try {
      await api.cancelAttempt(id, csrf);
      toast.success(zh ? '已发送取消请求' : 'Cancellation requested');
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setCancellingId(null);
    }
  }

  async function openBill(a: GatewayAttempt) {
    setBillAttempt(a);
    setBillData(null);
    setBillLoading(true);
    try {
      const res = await api.getAttemptBill(a.id);
      setBillData(res);
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
      setBillAttempt(null);
    } finally {
      setBillLoading(false);
    }
  }

  return (
    <div className="space-y-4">
      {/* Compact Stats Strip (New API Logs style) */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '筛选日志数' : 'Filtered Logs'}</div>
          <div className="mt-1 text-xl font-bold">{summary.total}</div>
        </Card>
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '成功请求' : 'Succeeded'}</div>
          <div className="mt-1 text-xl font-bold text-success">{summary.ok}</div>
        </Card>
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '失败请求' : 'Failed'}</div>
          <div className="mt-1 text-xl font-bold text-destructive">{summary.err}</div>
        </Card>
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '累计响应流量' : 'Total Response'}</div>
          <div className="mt-1 text-xl font-bold">{formatBytes(summary.bytes)}</div>
        </Card>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="text-lg">{zh ? '使用日志' : 'Usage Logs'}</CardTitle>
          <CardDescription>
            {isRoot
              ? zh
                ? '查看全平台网关推理请求记录、计费结算明细与错误码。'
                : 'Inspect platform-wide inference attempts, billing settlements, and errors.'
              : zh
                ? '查看您的网关推理调用日志与每笔请求的结算明细。'
                : 'Inspect your inference logs and per-request billing settlements.'}
          </CardDescription>
        </CardHeader>

        <CardContent className="space-y-4">
          {/* Filter Bar */}
          <div className="flex flex-wrap items-center gap-2.5">
            <div className="relative min-w-52 flex-1 sm:max-w-sm">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={zh ? '搜索请求 ID / 模型 / 路由 / 错误码...' : 'Search ID / model / route / error...'}
                className="h-9 pl-9"
              />
            </div>

            <Select value={stateFilter} onValueChange={setStateFilter}>
              <SelectTrigger className="h-9 w-36">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部状态' : 'All Status'}</SelectItem>
                <SelectItem value="succeeded">succeeded</SelectItem>
                <SelectItem value="failed">failed</SelectItem>
                <SelectItem value="running">running</SelectItem>
                <SelectItem value="cancelled">cancelled</SelectItem>
              </SelectContent>
            </Select>

            <Select value={modelFilter} onValueChange={setModelFilter}>
              <SelectTrigger className="h-9 w-48">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部模型' : 'All Models'}</SelectItem>
                {uniqueModels.map((m) => (
                  <SelectItem key={m} value={m} className="font-mono text-xs">
                    {m}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          {filtered.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-center">
              <Activity className="size-8 text-muted-foreground/50" />
              <p className="text-sm text-muted-foreground">{zh ? '暂无匹配的请求日志' : 'No matching logs'}</p>
            </div>
          ) : (
            <div className="rounded-lg border border-border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{zh ? '请求 ID' : 'Attempt ID'}</TableHead>
                    <TableHead>{zh ? '模型' : 'Model'}</TableHead>
                    <TableHead>{zh ? '状态' : 'Status'}</TableHead>
                    <TableHead>{zh ? '计量 / 完整性' : 'Metering'}</TableHead>
                    <TableHead>{zh ? '路由 / 错误' : 'Route / Error'}</TableHead>
                    <TableHead className="text-right">{zh ? '响应量' : 'Bytes'}</TableHead>
                    <TableHead className="text-right">{zh ? '操作' : 'Actions'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filtered.map((a) => (
                    <TableRow key={a.id}>
                      <TableCell>
                        <code className="text-xs text-muted-foreground">{a.id.slice(0, 14)}</code>
                        {isRoot && a.user_id && (
                          <div className="font-mono text-[11px] text-muted-foreground">
                            u:{a.user_id.slice(0, 8)}
                          </div>
                        )}
                      </TableCell>
                      <TableCell>
                        <Badge variant="secondary" className="font-mono text-[11px] font-normal">
                          {a.model || '—'}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <Badge variant={stateBadgeVariant(a.state)}>{a.state}</Badge>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-col gap-0.5 text-xs">
                          <span>{a.metering_state || '—'}</span>
                          <span className="text-[11px] text-muted-foreground">
                            {a.completeness || a.basis || '—'}
                          </span>
                        </div>
                      </TableCell>
                      <TableCell className="max-w-52">
                        <div className="truncate font-mono text-xs">{a.route || '—'}</div>
                        {a.error_code && (
                          <div className="truncate font-mono text-[11px] text-destructive">
                            {a.error_code}
                          </div>
                        )}
                      </TableCell>
                      <TableCell className="text-right font-mono text-xs">
                        {formatBytes(a.bytes_received)}
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="flex items-center justify-end gap-1">
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => void openBill(a)}
                            className="h-7 px-2 text-xs"
                          >
                            <Receipt className="size-3.5" />
                            {zh ? '账单' : 'Bill'}
                          </Button>
                          {CANCELLABLE.has(a.state) && (
                            <Button
                              variant="ghost"
                              size="sm"
                              disabled={cancellingId === a.id}
                              onClick={() => void handleCancel(a.id)}
                              className="h-7 px-2 text-xs text-destructive hover:text-destructive"
                            >
                              {cancellingId === a.id ? (
                                <Loader2 className="size-3.5 animate-spin" />
                              ) : (
                                <XCircle className="size-3.5" />
                              )}
                              {zh ? '取消' : 'Cancel'}
                            </Button>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Bill Detail Dialog */}
      <Dialog open={Boolean(billAttempt)} onOpenChange={(o) => !o && setBillAttempt(null)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{zh ? '请求计费明细' : 'Request Bill Details'}</DialogTitle>
            <DialogDescription className="font-mono text-xs">{billAttempt?.id}</DialogDescription>
          </DialogHeader>
          {billLoading ? (
            <div className="flex items-center justify-center gap-2 py-8 text-sm text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
              {t('loading')}
            </div>
          ) : billData ? (
            <div className="space-y-4">
              <div className="grid grid-cols-2 gap-3 rounded-lg border border-border bg-muted/40 p-3 text-sm">
                <div>
                  <div className="text-xs text-muted-foreground">{zh ? '预占金额' : 'Reserved'}</div>
                  <div className="font-mono font-semibold">
                    {formatNanosFixed(billData.reservation.reserved_nanos, billData.reservation.currency, 4)}
                  </div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">{zh ? '实扣结算' : 'Settled'}</div>
                  <div className="font-mono font-semibold text-primary">
                    {formatNanosFixed(billData.reservation.settled_nanos, billData.reservation.currency, 4)}
                  </div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">{zh ? '结算状态' : 'State'}</div>
                  <Badge variant="outline" className="mt-0.5">
                    {billData.reservation.state}
                  </Badge>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">{zh ? '估算器版本' : 'Estimator'}</div>
                  <code className="text-xs">{billData.output_estimator_version}</code>
                </div>
              </div>

              {billData.settlements.length > 0 && (
                <div className="space-y-1.5">
                  <div className="text-xs font-medium text-muted-foreground">
                    {zh ? '结算流水' : 'Settlement Events'}
                  </div>
                  <div className="divide-y divide-border rounded-lg border border-border">
                    {billData.settlements.map((s) => (
                      <div key={s.id} className="flex items-center justify-between px-3 py-2 text-xs">
                        <div>
                          <span className="font-medium">{s.kind}</span>
                          {s.reason && <span className="ml-2 text-muted-foreground">{s.reason}</span>}
                          {s.created_at ? (
                            <div className="text-[11px] text-muted-foreground">{formatUtcTime(s.created_at)}</div>
                          ) : null}
                        </div>
                        <span className="font-mono">
                          {formatNanosFixed(s.amount_nanos, billData.reservation.currency, 4)}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          ) : null}
        </DialogContent>
      </Dialog>
    </div>
  );
}
