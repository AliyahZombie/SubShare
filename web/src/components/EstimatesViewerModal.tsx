import { useEffect, useState } from 'react';
import { Loader2 } from 'lucide-react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Switch } from '@/components/ui/switch';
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
  formatCumulativePercent,
  formatUsd,
  formatUtcMs,
  makeBucketKey,
  normalizeWindowKind,
  pickDefaultBucketKey,
  type BucketSummary,
  type CredentialRow,
  type EstimatesResponse,
} from '../api';
import { useI18n } from '../i18n';

interface EstimatesViewerModalProps {
  credential: CredentialRow;
  onClose: () => void;
}

export default function EstimatesViewerModal({ credential, onClose }: EstimatesViewerModalProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const [data, setData] = useState<EstimatesResponse | null>(null);
  const [selectedBucketKey, setSelectedBucketKey] = useState<string | null>(null);
  const [validOnly, setValidOnly] = useState(true);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);

  async function load(bucket?: BucketSummary | null, before = 0, append = false) {
    if (append) setLoadingMore(true);
    else setLoading(true);
    try {
      const res = await api.getEstimates(credential.id, {
        before,
        limit: 20,
        validOnly,
        group: bucket?.quota_group,
        limitId: bucket?.limit_id,
        windowKind: bucket ? normalizeWindowKind(bucket.window_kind) : undefined,
      });
      setData((prev) =>
        append && prev
          ? { ...res, samples: [...prev.samples, ...res.samples] }
          : res
      );
      if (!bucket && !append && res.buckets && res.buckets.length > 0 && !selectedBucketKey) {
        const def = pickDefaultBucketKey(res.buckets);
        if (def) setSelectedBucketKey(def);
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setLoading(false);
      setLoadingMore(false);
    }
  }

  useEffect(() => {
    void load(null, 0, false);
  }, [credential.id, validOnly]);

  const buckets = data?.buckets ?? data?.summary?.buckets ?? [];
  const activeBucket = buckets.find((b) => makeBucketKey(b) === selectedBucketKey) ?? null;

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[88vh] overflow-y-auto sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>
            {zh ? `订阅窗口价值估算 — ${credential.alias_name}` : `Valuation Estimates — ${credential.alias_name}`}
          </DialogTitle>
          <DialogDescription>
            {zh
              ? '基于网关观测到的实际消耗与官方价格目录计算的条件参考价值（USD）。'
              : 'Conditional reference valuation (USD) derived from observed gateway usage.'}
          </DialogDescription>
        </DialogHeader>

        {loading && !data ? (
          <div className="flex items-center justify-center gap-2 py-12 text-sm text-muted-foreground">
            <Loader2 className="size-4 animate-spin" />
            {t('loading')}
          </div>
        ) : (
          <div className="space-y-4">
            {/* Bucket selector cards */}
            {buckets.length > 0 && (
              <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
                {buckets.map((b) => {
                  const key = makeBucketKey(b);
                  const active = key === selectedBucketKey;
                  const kind = normalizeWindowKind(b.window_kind);
                  return (
                    <button
                      key={key}
                      type="button"
                      onClick={() => {
                        setSelectedBucketKey(key);
                        void load(b, 0, false);
                      }}
                      className={`rounded-lg border p-3 text-left transition-colors ${
                        active
                          ? 'border-primary bg-[var(--active)]/60'
                          : 'border-border bg-card hover:bg-accent/50'
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="truncate text-xs font-semibold">{b.quota_group}</span>
                        <Badge variant={kind === 'weekly' ? 'info' : 'warning'} className="text-[10px]">
                          {kind}
                        </Badge>
                      </div>
                      <div className="mt-1.5 font-mono text-lg font-bold">
                        {formatUsd(b.pooled_value_usd, 2)}
                      </div>
                      <div className="mt-1 flex items-center justify-between text-[11px] text-muted-foreground">
                        <span>n={b.n}</span>
                        <span>Δu={formatCumulativePercent(b.total_delta_u, 1)}</span>
                      </div>
                    </button>
                  );
                })}
              </div>
            )}

            <div className="flex items-center justify-between">
              <div className="text-xs text-muted-foreground">
                {zh ? `有效样本：${data?.n ?? 0} / 总样本：${data?.total ?? 0}` : `Valid: ${data?.n ?? 0} / Total: ${data?.total ?? 0}`}
              </div>
              <label className="flex items-center gap-2 text-xs">
                <Switch checked={validOnly} onCheckedChange={setValidOnly} />
                <span>{zh ? '仅显示有效样本' : 'Valid samples only'}</span>
              </label>
            </div>

            {!data || data.samples.length === 0 ? (
              <p className="py-8 text-center text-sm text-muted-foreground">
                {zh ? '暂无估算样本' : 'No estimate samples'}
              </p>
            ) : (
              <div className="rounded-lg border border-border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{zh ? '观测时间' : 'Observed'}</TableHead>
                      <TableHead>{zh ? '配额组 / 窗口' : 'Group / Window'}</TableHead>
                      <TableHead className="text-right">Δu</TableHead>
                      <TableHead className="text-right">{zh ? '消耗 (USD)' : 'Spend'}</TableHead>
                      <TableHead className="text-right">{zh ? '窗口估值' : 'Window Value'}</TableHead>
                      <TableHead>{zh ? '状态 / 排除原因' : 'Status'}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {data.samples.map((s) => (
                      <TableRow key={s.sequence}>
                        <TableCell className="whitespace-nowrap text-xs text-muted-foreground">
                          {formatUtcMs(s.observed_at_ms)}
                        </TableCell>
                        <TableCell className="text-xs">
                          <div className="font-medium">{s.quota_group}</div>
                          <div className="font-mono text-[11px] text-muted-foreground">
                            {s.window_kind || s.limit_id}
                          </div>
                        </TableCell>
                        <TableCell className="text-right font-mono text-xs">
                          {formatCumulativePercent(s.delta_u, 1)}
                        </TableCell>
                        <TableCell className="text-right font-mono text-xs">
                          {formatUsd(s.usd_base, 2)}
                        </TableCell>
                        <TableCell className="text-right font-mono text-xs font-medium">
                          {formatUsd(s.window_value_usd, 2)}
                        </TableCell>
                        <TableCell>
                          {s.exclusion_reason ? (
                            <Badge variant="secondary" className="font-mono text-[10px]">
                              {s.exclusion_reason}
                            </Badge>
                          ) : (
                            <Badge variant="success" className="text-[10px]">
                              {zh ? '有效' : 'valid'}
                            </Badge>
                          )}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            )}

            {data?.has_more && (
              <div className="flex justify-center">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={loadingMore}
                  onClick={() => void load(activeBucket, data.next_before ?? 0, true)}
                >
                  {loadingMore && <Loader2 className="size-3.5 animate-spin" />}
                  {zh ? '加载更多' : 'Load More'}
                </Button>
              </div>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
