import { useEffect, useState } from 'react';
import { Loader2, RefreshCw } from 'lucide-react';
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
import { Progress } from '@/components/ui/progress';
import {
  api,
  ApiError,
  formatPercentFromFraction,
  formatResetCountdown,
  formatUtcMs,
  rationalToNumber,
  type CredentialRow,
  type QuotaObservation,
} from '../api';
import { useI18n } from '../i18n';

interface QuotaViewerModalProps {
  credential: CredentialRow;
  onClose: () => void;
}

export default function QuotaViewerModal({ credential, onClose }: QuotaViewerModalProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const [observations, setObservations] = useState<QuotaObservation[]>([]);
  const [nextBefore, setNextBefore] = useState<number>(0);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);

  async function fetchPage(before = 0, append = false) {
    if (append) setLoadingMore(true);
    else setLoading(true);
    try {
      const res = await api.getQuotaHistory(credential.id, { before, limit: 20 });
      setObservations((prev) => (append ? [...prev, ...(res.observations ?? [])] : res.observations ?? []));
      setNextBefore(res.next_before ?? 0);
      setHasMore(Boolean(res.has_more));
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setLoading(false);
      setLoadingMore(false);
    }
  }

  useEffect(() => {
    void fetchPage(0, false);
  }, [credential.id]);

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader className="flex flex-row items-start justify-between gap-3">
          <div>
            <DialogTitle>
              {zh ? `配额观测历史 — ${credential.alias_name}` : `Quota History — ${credential.alias_name}`}
            </DialogTitle>
            <DialogDescription className="font-mono text-xs">{credential.alias_email}</DialogDescription>
          </div>
          <Button variant="outline" size="xs" disabled={loading} onClick={() => void fetchPage(0, false)}>
            <RefreshCw className={`size-3 ${loading ? 'animate-spin' : ''}`} />
            {zh ? '刷新' : 'Refresh'}
          </Button>
        </DialogHeader>

        {loading ? (
          <div className="flex items-center justify-center gap-2 py-12 text-sm text-muted-foreground">
            <Loader2 className="size-4 animate-spin" />
            {t('loading')}
          </div>
        ) : observations.length === 0 ? (
          <p className="py-10 text-center text-sm text-muted-foreground">
            {zh ? '暂无配额观测记录' : 'No quota observations yet'}
          </p>
        ) : (
          <div className="space-y-3">
            {observations.map((obs) => (
              <div key={obs.id} className="space-y-2.5 rounded-lg border border-border bg-muted/20 p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex items-center gap-2">
                    <Badge variant={obs.status === 'success' ? 'success' : 'destructive'}>
                      {obs.status}
                    </Badge>
                    <span className="font-mono text-muted-foreground">
                      #{obs.sequence} · v{obs.credential_version}
                    </span>
                    {obs.error_code && (
                      <code className="text-destructive">{obs.error_code}</code>
                    )}
                  </div>
                  <span className="text-muted-foreground">{formatUtcMs(obs.observed_at_ms)}</span>
                </div>

                {obs.snapshots && obs.snapshots.length > 0 ? (
                  <div className="grid gap-2 sm:grid-cols-2">
                    {obs.snapshots.map((s, idx) => {
                      const frac = rationalToNumber(s.remaining);
                      const pct = frac != null ? Math.round(Math.max(0, Math.min(1, frac)) * 100) : 0;
                      const groupName = s.quota_group || s.group || 'default';
                      const winName = s.window_kind || s.window || s.limit_id || s.limit || `W${idx + 1}`;
                      return (
                        <div
                          key={`${groupName}-${winName}-${idx}`}
                          className={`rounded-md border border-border bg-card p-2.5 ${s.disabled ? 'opacity-50' : ''}`}
                        >
                          <div className="flex items-center justify-between gap-2 text-xs">
                            <span className="truncate font-medium">{groupName}</span>
                            <Badge variant="outline" className="h-4 px-1 font-mono text-[10px]">
                              {winName}
                            </Badge>
                          </div>
                          <div className="mt-2 flex items-center justify-between text-xs">
                            <span className="font-mono font-semibold">
                              {formatPercentFromFraction(s.remaining, 1)}
                            </span>
                            {s.reset_at && (
                              <span className="text-[11px] text-muted-foreground">
                                {formatResetCountdown(s.reset_at, Date.now(), locale)}
                              </span>
                            )}
                          </div>
                          <Progress
                            value={pct}
                            className="mt-1.5 h-1.5"
                            indicatorClassName={
                              pct <= 20 ? 'bg-destructive' : pct <= 50 ? 'bg-warning' : 'bg-success'
                            }
                          />
                        </div>
                      );
                    })}
                  </div>
                ) : (
                  <p className="text-xs text-muted-foreground">{zh ? '无配额快照数据' : 'No snapshots'}</p>
                )}
              </div>
            ))}

            {hasMore && (
              <div className="flex justify-center pt-2">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={loadingMore}
                  onClick={() => void fetchPage(nextBefore, true)}
                >
                  {loadingMore && <Loader2 className="size-3.5 animate-spin" />}
                  {zh ? '加载更早记录' : 'Load More'}
                </Button>
              </div>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
