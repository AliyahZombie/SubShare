import { useEffect, useMemo, useState } from 'react';
import { Check, Loader2, Pencil, Radar, RefreshCw, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Label } from '@/components/ui/label';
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
  formatCumulativePercent,
  formatUsd,
  makeBucketKey,
  normalizeWindowKind,
  type BucketSummary,
  type CredentialRow,
  type QuotaBinding,
  type QuotaGroupResult,
  type QuotaGroupView,
} from '../api';
import { useI18n, type MessageKey } from '../i18n';

interface Props {
  credentials: CredentialRow[];
  credentialId: string;
  onCredentialChange: (id: string) => void;
  csrf: string;
}

const reasonKeys: Record<string, MessageKey> = {
  family_mismatch: 'quotaReasonFamily',
  multiple_quota_groups: 'quotaReasonMultiple',
  conflicting_model_groups: 'quotaReasonConflict',
  single_shared_group: 'quotaReasonSingle',
  explicit_model_group: 'quotaReasonExplicit',
  no_enabled_quota_groups: 'quotaReasonNoEnabled',
};

export function QuotaGroupsPanel({
  credentials,
  credentialId,
  onCredentialChange,
  csrf,
}: Props) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const activeCredentials = useMemo(
    () => credentials.filter((c) => c.status !== 'revoked'),
    [credentials]
  );

  const [id, setId] = useState(() => {
    if (credentialId && activeCredentials.some((c) => c.id === credentialId)) {
      return credentialId;
    }
    return activeCredentials[0]?.id || '';
  });

  const [view, setView] = useState<QuotaGroupView | null>(null);
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [editing, setEditing] = useState<string | null>(null);
  const [group, setGroup] = useState('');
  const [deleting, setDeleting] = useState<string | null>(null);
  const [result, setResult] = useState<QuotaGroupResult | null>(null);

  const notifyErr = (e: unknown) =>
    toast.error(t('errorPrefix') + (e instanceof ApiError ? e.code : String(e)));

  useEffect(() => {
    if (credentialId && activeCredentials.some((c) => c.id === credentialId)) {
      setId(credentialId);
    }
  }, [credentialId, activeCredentials]);

  useEffect(() => {
    if (!id || !activeCredentials.some((c) => c.id === id)) {
      setId(activeCredentials[0]?.id || '');
    }
  }, [activeCredentials, id]);

  useEffect(() => {
    let current = true;
    setView(null);
    setResult(null);
    setEditing(null);
    setDeleting(null);
    if (!id) return;
    setLoading(true);
    void api
      .getQuotaGroups(id)
      .then((v) => {
        if (current) setView(v);
      })
      .catch((e) => {
        if (current) notifyErr(e);
      })
      .finally(() => {
        if (current) setLoading(false);
      });
    return () => {
      current = false;
    };
  }, [id]);

  async function refresh() {
    if (!id) return;
    setView(await api.getQuotaGroups(id));
  }

  async function sync(reprobe: boolean) {
    setBusy(true);
    try {
      const r = await api.syncQuotaGroups(id, reprobe, csrf);
      setResult(r);
      await refresh();
      toast.success(reprobe ? t('quotaReprobe') : t('quotaSync'));
    } catch (e) {
      notifyErr(e);
    } finally {
      setBusy(false);
    }
  }

  async function save() {
    if (!editing || !group) return;
    setBusy(true);
    try {
      await api.bindQuotaGroup(id, editing, group, csrf);
      setEditing(null);
      setResult(null);
      await refresh();
      toast.success(t('quotaSaved'));
    } catch (e) {
      notifyErr(e);
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (!deleting) return;
    setBusy(true);
    try {
      await api.deleteQuotaGroup(id, deleting, csrf);
      setDeleting(null);
      setResult(null);
      await refresh();
      toast.success(t('quotaDeleted'));
    } catch (e) {
      notifyErr(e);
    } finally {
      setBusy(false);
    }
  }

  async function confirm(b: QuotaBinding) {
    const choices = b.evidence_json.candidates || [];
    if (choices.length !== 1) {
      edit(b.native, b.quota_group);
      return;
    }
    setBusy(true);
    try {
      await api.bindQuotaGroup(id, b.native, choices[0], csrf);
      setResult(null);
      await refresh();
      toast.success(t('quotaSaved'));
    } catch (e) {
      notifyErr(e);
    } finally {
      setBusy(false);
    }
  }

  function edit(native: string, selected = '') {
    setEditing(native);
    setGroup(selected || view?.available_groups[0] || '');
  }

  function evidence(b: QuotaBinding) {
    const reason = b.evidence_json.reason;
    return reason ? (reasonKeys[reason] ? t(reasonKeys[reason]) : reason) : t('quotaReasonManual');
  }

  const estimateBuckets: BucketSummary[] =
    view?.estimate_buckets ?? view?.estimate_summary?.buckets ?? [];

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="text-lg">{t('tabQuotaGroups')}</CardTitle>
            <CardDescription>{t('quotaGroupsDesc')}</CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Select
              value={id}
              onValueChange={(next) => {
                setId(next);
                onCredentialChange(next);
              }}
              disabled={activeCredentials.length === 0}
            >
              <SelectTrigger className="h-9 w-56">
                <SelectValue placeholder={t('quotaCredential')} />
              </SelectTrigger>
              <SelectContent>
                {activeCredentials.map((c) => (
                  <SelectItem key={c.id} value={c.id}>
                    {c.alias_name} ({c.alias_email})
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Button
              variant="outline"
              size="sm"
              disabled={!id || busy}
              onClick={() => void sync(false)}
            >
              <RefreshCw className={`size-3.5 ${busy ? 'animate-spin' : ''}`} />
              {t('quotaSync')}
            </Button>
            <Button size="sm" disabled={!id || busy} onClick={() => void sync(true)}>
              <Radar className="size-3.5" />
              {t('quotaReprobe')}
            </Button>
          </div>
        </CardHeader>

        <CardContent className="space-y-5">
          {result && (
            <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/40 px-3.5 py-2.5 text-xs">
              <Badge variant="success">
                {t('quotaBoundCount')}: {result.summary.bound}
              </Badge>
              <Badge variant="warning">
                {t('quotaPendingCount')}: {result.summary.pending}
              </Badge>
              <Badge variant="secondary">
                {t('quotaSkippedCount')}: {result.summary.skipped}
              </Badge>
            </div>
          )}

          {loading ? (
            <div className="flex items-center justify-center gap-2 py-12 text-sm text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
              {t('quotaLoading')}
            </div>
          ) : !view ? (
            <p className="py-10 text-center text-sm text-muted-foreground">{t('quotaEmpty')}</p>
          ) : (
            <>
              {/* Valuation Buckets Summary */}
              {estimateBuckets.length > 0 && (
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                  {estimateBuckets.map((b) => {
                    const kind = normalizeWindowKind(b.window_kind);
                    return (
                      <div key={makeBucketKey(b)} className="rounded-lg border border-border bg-muted/20 p-3">
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate text-xs font-semibold">{b.quota_group}</span>
                          <Badge variant={kind === 'weekly' ? 'info' : 'warning'} className="text-[10px]">
                            {kind}
                          </Badge>
                        </div>
                        <div className="mt-1.5 font-mono text-lg font-bold">
                          {formatUsd(b.pooled_value_usd, 2)}
                        </div>
                        <div className="mt-0.5 text-[11px] text-muted-foreground">
                          n={b.n} · Δu={formatCumulativePercent(b.total_delta_u, 1)}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}

              {/* Active Bindings Table */}
              <div className="space-y-2">
                <h3 className="text-sm font-semibold">
                  {t('quotaBindings')} ({view.bindings.length})
                </h3>
                <div className="rounded-lg border border-border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t('modelName')}</TableHead>
                        <TableHead>{t('quotaGroup')}</TableHead>
                        <TableHead>{t('quotaSource')}</TableHead>
                        <TableHead>{t('quotaEvidence')}</TableHead>
                        <TableHead className="text-right">{t('quotaActions')}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {view.bindings.length === 0 ? (
                        <TableRow>
                          <TableCell colSpan={5} className="py-6 text-center text-xs text-muted-foreground">
                            {t('quotaEmpty')}
                          </TableCell>
                        </TableRow>
                      ) : (
                        view.bindings.map((b) => (
                          <TableRow key={b.native}>
                            <TableCell className="font-mono text-xs">{b.native}</TableCell>
                            <TableCell>
                              <Badge variant="info">{b.quota_group}</Badge>
                            </TableCell>
                            <TableCell>
                              <Badge variant="secondary" className="text-[11px]">
                                {b.source}
                              </Badge>
                            </TableCell>
                            <TableCell className="text-xs text-muted-foreground">{evidence(b)}</TableCell>
                            <TableCell className="text-right">
                              <div className="flex justify-end gap-1">
                                <Button
                                  size="xs"
                                  variant="ghost"
                                  onClick={() => edit(b.native, b.quota_group)}
                                >
                                  <Pencil className="size-3" />
                                  {t('quotaEdit')}
                                </Button>
                                <Button
                                  size="xs"
                                  variant="ghost"
                                  onClick={() => setDeleting(b.native)}
                                  className="text-destructive hover:text-destructive"
                                >
                                  <Trash2 className="size-3" />
                                  {t('quotaDelete')}
                                </Button>
                              </div>
                            </TableCell>
                          </TableRow>
                        ))
                      )}
                    </TableBody>
                  </Table>
                </div>
              </div>

              {/* Pending Candidates */}
              {view.pending.length > 0 && (
                <div className="space-y-2">
                  <h3 className="text-sm font-semibold">
                    {t('quotaPending')} ({view.pending.length})
                  </h3>
                  <div className="rounded-lg border border-border">
                    <Table>
                      <TableHeader>
                        <TableRow>
                          <TableHead>{t('modelName')}</TableHead>
                          <TableHead>{t('quotaEvidence')}</TableHead>
                          <TableHead className="text-right">{t('quotaActions')}</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {view.pending.map((b) => (
                          <TableRow key={b.native}>
                            <TableCell className="font-mono text-xs">{b.native}</TableCell>
                            <TableCell className="text-xs text-muted-foreground">{evidence(b)}</TableCell>
                            <TableCell className="text-right">
                              <Button size="xs" disabled={busy} onClick={() => void confirm(b)}>
                                <Check className="size-3" />
                                {t('quotaBind')}
                              </Button>
                            </TableCell>
                          </TableRow>
                        ))}
                      </TableBody>
                    </Table>
                  </div>
                </div>
              )}

              {/* Unbound Models */}
              {view.unbound.length > 0 && (
                <div className="space-y-2">
                  <h3 className="text-sm font-semibold">
                    {t('quotaUnbound')} ({view.unbound.length})
                  </h3>
                  <div className="flex flex-wrap gap-2">
                    {view.unbound.map((m) => (
                      <Button
                        key={m}
                        size="xs"
                        variant="outline"
                        disabled={view.available_groups.length === 0}
                        onClick={() => edit(m)}
                        className="font-mono"
                      >
                        {m}
                      </Button>
                    ))}
                  </div>
                </div>
              )}
            </>
          )}
        </CardContent>
      </Card>

      {/* Edit Binding Modal */}
      <Dialog open={Boolean(editing)} onOpenChange={(o) => !o && setEditing(null)}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>{t('quotaEdit')}</DialogTitle>
          </DialogHeader>
          <div className="space-y-3">
            <div className="font-mono text-xs text-muted-foreground">{editing}</div>
            <div className="space-y-1.5">
              <Label>{t('quotaChooseGroup')}</Label>
              <Select value={group} onValueChange={setGroup}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {(view?.available_groups ?? []).map((g) => (
                    <SelectItem key={g} value={g}>
                      {g}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setEditing(null)}>
              {t('quotaCancel')}
            </Button>
            <Button disabled={busy || !group} onClick={() => void save()}>
              {busy && <Loader2 className="size-4 animate-spin" />}
              {t('quotaSave')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete Binding Confirm */}
      <AlertDialog open={Boolean(deleting)} onOpenChange={(o) => !o && setDeleting(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('quotaDelete')}</AlertDialogTitle>
            <AlertDialogDescription>{t('quotaDeleteWarning')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('quotaCancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => void remove()}
              disabled={busy}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {zh ? '确认删除' : 'Delete'}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
