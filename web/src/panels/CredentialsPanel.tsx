import { lazy, Suspense, useMemo, useState, type FormEvent } from 'react';
import {
  Activity,
  BarChart3,
  Clock,
  Gauge,
  Loader2,
  MoreHorizontal,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Server,
  Trash2,
  Zap,
} from 'lucide-react';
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
import { Card, CardContent } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Progress } from '@/components/ui/progress';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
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
  formatPercentFromFraction,
  formatResetCountdown,
  randomKey,
  rationalToNumber,
  type BillingGroupRow,
  type CredentialRow,
} from '../api';
import { AddAccountModal } from '../components/AddAccountModal';
import { CompactModelList } from '../components/CompactModelList';
import { ModelWhitelistEditor, parseModels, validModels } from '../components/ModelWhitelistEditor';
import { useI18n } from '../i18n';

const QuotaViewerModal = lazy(() => import('../components/QuotaViewerModal'));
const EstimatesViewerModal = lazy(() => import('../components/EstimatesViewerModal'));

interface CredentialsPanelProps {
  credentials: CredentialRow[];
  groups: BillingGroupRow[];
  samplerAvailable: boolean;
  oauthAvailable: boolean;
  csrf: string;
  onRefresh: () => Promise<void>;
  onManageQuota: (id: string) => void;
}

const EGRESS_MODES = ['direct', 'http', 'https', 'socks5'] as const;
const CRED_STATUSES = ['active', 'disabled', 'reauth'] as const;

type StatusTab = 'all' | 'healthy' | 'degraded' | 'reauth' | 'disabled' | 'revoked';

function isBackoffActive(c: CredentialRow, nowSec: number): boolean {
  return Boolean(c.backoff_until && c.backoff_until > nowSec);
}

function isHealthyAccount(c: CredentialRow, nowSec: number): boolean {
  return c.status === 'active' && !isBackoffActive(c, nowSec) && c.quota_state !== 'exhausted';
}

function isDegradedAccount(c: CredentialRow, nowSec: number): boolean {
  if (c.status === 'revoked' || c.status === 'disabled') return false;
  return c.status === 'reauth' || isBackoffActive(c, nowSec) || c.quota_state === 'exhausted';
}

function progressTone(pct: number): string {
  if (pct <= 20) return 'bg-destructive';
  if (pct <= 50) return 'bg-warning';
  return 'bg-success';
}

export function CredentialsPanel({
  credentials,
  groups,
  samplerAvailable,
  oauthAvailable,
  csrf,
  onRefresh,
  onManageQuota,
}: CredentialsPanelProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';
  const nowSec = Math.floor(Date.now() / 1000);

  // Filters
  const [search, setSearch] = useState('');
  const [statusTab, setStatusTab] = useState<StatusTab>('all');
  const [groupFilter, setGroupFilter] = useState('all');
  const [egressFilter, setEgressFilter] = useState('all');

  // Selection for batch actions
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [batchGroup, setBatchGroup] = useState('');
  const [batchBusy, setBatchBusy] = useState(false);

  // Per-row quick busy states
  const [togglingId, setTogglingId] = useState<string | null>(null);
  const [samplingId, setSamplingId] = useState<string | null>(null);

  // Modals
  const [addOpen, setAddOpen] = useState(false);
  const [editTarget, setEditTarget] = useState<CredentialRow | null>(null);
  const [editAlias, setEditAlias] = useState('');
  const [editEmail, setEditEmail] = useState('');
  const [editGroup, setEditGroup] = useState('default');
  const [editStatus, setEditStatus] = useState('active');
  const [editEgress, setEditEgress] = useState('direct');
  const [editProxy, setEditProxy] = useState('');
  const [editConcurrency, setEditConcurrency] = useState('1');
  const [editPriority, setEditPriority] = useState('0');
  const [editModels, setEditModels] = useState('');
  const [editSubmitting, setEditSubmitting] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<CredentialRow | null>(null);
  const [deleteSubmitting, setDeleteSubmitting] = useState(false);

  const [quotaCred, setQuotaCred] = useState<CredentialRow | null>(null);
  const [estCred, setEstCred] = useState<CredentialRow | null>(null);

  const groupMap = useMemo(() => {
    const m = new Map<string, BillingGroupRow>();
    for (const g of groups) m.set(g.id, g);
    return m;
  }, [groups]);

  // Sub2API KPI counts
  const kpi = useMemo(() => {
    const nonRevoked = credentials.filter((c) => c.status !== 'revoked');
    const healthy = nonRevoked.filter((c) => isHealthyAccount(c, nowSec));
    const degraded = nonRevoked.filter((c) => isDegradedAccount(c, nowSec));
    const disabled = nonRevoked.filter((c) => c.status === 'disabled');
    const revoked = credentials.length - nonRevoked.length;
    const totalConcurrency = healthy.reduce((sum, c) => sum + (c.max_concurrency || 0), 0);
    return {
      total: nonRevoked.length,
      healthy: healthy.length,
      degraded: degraded.length,
      disabled: disabled.length,
      revoked,
      totalConcurrency,
    };
  }, [credentials, nowSec]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return credentials.filter((c) => {
      if (statusTab === 'all' && c.status === 'revoked') return false;
      if (statusTab === 'healthy' && !isHealthyAccount(c, nowSec)) return false;
      if (statusTab === 'degraded' && !isDegradedAccount(c, nowSec)) return false;
      if (statusTab === 'reauth' && c.status !== 'reauth') return false;
      if (statusTab === 'disabled' && c.status !== 'disabled') return false;
      if (statusTab === 'revoked' && c.status !== 'revoked') return false;
      if (groupFilter !== 'all' && c.group_id !== groupFilter) return false;
      if (egressFilter !== 'all' && (c.egress_mode || 'direct') !== egressFilter) return false;
      if (q) {
        const hay = `${c.alias_name} ${c.alias_email} ${c.id} ${c.subject ?? ''}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [credentials, search, statusTab, groupFilter, egressFilter, nowSec]);

  const selectableFiltered = useMemo(
    () => filtered.filter((c) => c.status !== 'revoked'),
    [filtered]
  );

  const allSelected =
    selectableFiltered.length > 0 && selectableFiltered.every((c) => selectedIds.has(c.id));

  function toggleSelectAll() {
    if (allSelected) {
      setSelectedIds(new Set());
    } else {
      setSelectedIds(new Set(selectableFiltered.map((c) => c.id)));
    }
  }

  function toggleSelect(id: string) {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  async function handleQuickToggle(c: CredentialRow, nextActive: boolean) {
    setTogglingId(c.id);
    try {
      await api.saveCredential(
        {
          id: c.id,
          version: c.version,
          alias_name: c.alias_name,
          alias_email: c.alias_email,
          group_id: c.group_id,
          status: nextActive ? 'active' : 'disabled',
          egress_mode: c.egress_mode || 'direct',
          proxy_url: '',
          max_concurrency: c.max_concurrency,
          priority: c.priority ?? 0,
          models: c.models ?? [],
        },
        csrf
      );
      toast.success(
        nextActive
          ? zh
            ? `已启用账号 ${c.alias_name}`
            : `Enabled ${c.alias_name}`
          : zh
            ? `已禁用账号 ${c.alias_name}`
            : `Disabled ${c.alias_name}`
      );
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setTogglingId(null);
    }
  }

  async function handleQuickSample(c: CredentialRow) {
    if (!samplerAvailable) return;
    setSamplingId(c.id);
    try {
      await api.runQuotaSample(c.id, randomKey('quota'), csrf);
      toast.success(zh ? `已触发 ${c.alias_name} 配额采集` : `Sampled quota for ${c.alias_name}`);
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setSamplingId(null);
    }
  }

  async function handleBatch(action: 'enable' | 'disable' | 'set_group', groupId?: string) {
    const ids = Array.from(selectedIds);
    if (ids.length === 0) return;
    setBatchBusy(true);
    try {
      const res = await api.batchCredentials({ action, ids, group_id: groupId }, csrf);
      toast.success(
        zh
          ? `批量操作完成：成功 ${res.updated} 个${res.failed.length ? `，失败 ${res.failed.length} 个` : ''}`
          : `Batch updated ${res.updated} accounts${res.failed.length ? ` (${res.failed.length} failed)` : ''}`
      );
      setSelectedIds(new Set());
      setBatchGroup('');
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setBatchBusy(false);
    }
  }

  async function handleBatchSample() {
    if (!samplerAvailable) return;
    const ids = Array.from(selectedIds);
    if (ids.length === 0) return;
    setBatchBusy(true);
    let ok = 0;
    let fail = 0;
    for (const id of ids) {
      try {
        await api.runQuotaSample(id, randomKey('quota'), csrf);
        ok++;
      } catch {
        fail++;
      }
    }
    toast.success(
      zh
        ? `批量采集完成：成功 ${ok} 个${fail ? `，跳过/失败 ${fail} 个` : ''}`
        : `Batch sampled ${ok} accounts${fail ? ` (${fail} failed)` : ''}`
    );
    setBatchBusy(false);
    await onRefresh();
  }

  function openEdit(c: CredentialRow) {
    setEditTarget(c);
    setEditAlias(c.alias_name);
    setEditEmail(c.alias_email);
    setEditGroup(c.group_id);
    setEditStatus(c.status);
    setEditEgress(c.egress_mode || 'direct');
    setEditProxy('');
    setEditConcurrency(String(c.max_concurrency || 1));
    setEditPriority(String(c.priority ?? 0));
    setEditModels((c.models ?? []).join('\n'));
  }

  async function handleEditSubmit(e: FormEvent) {
    e.preventDefault();
    if (!editTarget || !validModels(editModels)) return;
    setEditSubmitting(true);
    try {
      await api.saveCredential(
        {
          id: editTarget.id,
          version: editTarget.version,
          alias_name: editAlias.trim(),
          alias_email: editEmail.trim(),
          group_id: editGroup,
          status: editStatus,
          egress_mode: editEgress,
          proxy_url: editProxy,
          max_concurrency: Math.max(1, Number(editConcurrency) || 1),
          priority: Number(editPriority) || 0,
          models: parseModels(editModels),
        },
        csrf
      );
      toast.success(t('credSaved'));
      setEditTarget(null);
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setEditSubmitting(false);
    }
  }

  async function handleDeleteConfirm() {
    if (!deleteTarget) return;
    setDeleteSubmitting(true);
    try {
      await api.deleteCredential(deleteTarget.id, deleteTarget.version, csrf);
      toast.success(t('credDeleted'));
      setDeleteTarget(null);
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setDeleteSubmitting(false);
    }
  }

  const statusPills: Array<{ id: StatusTab; label: string; count: number }> = [
    { id: 'all', label: zh ? '全部' : 'All', count: kpi.total },
    { id: 'healthy', label: zh ? '正常' : 'Healthy', count: kpi.healthy },
    { id: 'degraded', label: zh ? '异常/冷却' : 'Degraded', count: kpi.degraded },
    { id: 'disabled', label: zh ? '已禁用' : 'Disabled', count: kpi.disabled },
    ...(kpi.revoked > 0
      ? [{ id: 'revoked' as StatusTab, label: zh ? '已吊销' : 'Revoked', count: kpi.revoked }]
      : []),
  ];

  return (
    <div className="space-y-4">
      {/* Sub2API-style 5-card KPI Strip */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-5">
        <Card className="p-3.5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>{zh ? '账号总数' : 'Total Accounts'}</span>
            <Server className="size-3.5" />
          </div>
          <div className="mt-1 text-2xl font-bold">{kpi.total}</div>
        </Card>
        <Card className="p-3.5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>{zh ? '健康可调度' : 'Healthy'}</span>
            <span className="size-2 rounded-full bg-success" />
          </div>
          <div className="mt-1 text-2xl font-bold text-success">{kpi.healthy}</div>
        </Card>
        <Card className="p-3.5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>{zh ? '冷却 / 需重登' : 'Degraded / Reauth'}</span>
            <span className="size-2 rounded-full bg-warning" />
          </div>
          <div className="mt-1 text-2xl font-bold text-warning">{kpi.degraded}</div>
        </Card>
        <Card className="p-3.5">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>{zh ? '已禁用' : 'Disabled'}</span>
            <span className="size-2 rounded-full bg-muted-foreground" />
          </div>
          <div className="mt-1 text-2xl font-bold text-muted-foreground">{kpi.disabled}</div>
        </Card>
        <Card className="col-span-2 p-3.5 sm:col-span-1">
          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span>{zh ? '可用并发容量' : 'Active Concurrency'}</span>
            <Zap className="size-3.5 text-primary" />
          </div>
          <div className="mt-1 text-2xl font-bold text-primary">{kpi.totalConcurrency}</div>
        </Card>
      </div>

      {/* Main Account Pool Card */}
      <Card>
        <CardContent className="space-y-4 p-4 sm:p-5">
          {/* Top Action & Filter Toolbar */}
          <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
            {/* Status filter pills */}
            <div className="flex flex-wrap items-center gap-1.5">
              {statusPills.map((pill) => (
                <button
                  key={pill.id}
                  type="button"
                  onClick={() => {
                    setStatusTab(pill.id);
                    setSelectedIds(new Set());
                  }}
                  className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors ${
                    statusTab === pill.id
                      ? 'bg-[var(--active)] text-[var(--active-fg)]'
                      : 'bg-muted/60 text-muted-foreground hover:bg-muted hover:text-foreground'
                  }`}
                >
                  <span>{pill.label}</span>
                  <span className="rounded-full bg-background/80 px-1.5 py-0.2 text-[10px]">
                    {pill.count}
                  </span>
                </button>
              ))}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" onClick={() => setAddOpen(true)}>
                <Plus className="size-4" />
                {zh ? '添加账号' : 'Add Account'}
              </Button>
            </div>
          </div>

          {/* Search & Secondary Filters */}
          <div className="flex flex-wrap items-center gap-2.5">
            <div className="relative min-w-52 flex-1 sm:max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={zh ? '搜索别名 / 邮箱 / ID...' : 'Search alias / email / ID...'}
                className="h-9 pl-9"
              />
            </div>

            <Select value={groupFilter} onValueChange={setGroupFilter}>
              <SelectTrigger className="h-9 w-40">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部分组' : 'All Groups'}</SelectItem>
                {groups.map((g) => (
                  <SelectItem key={g.id} value={g.id}>
                    {g.name} ({g.multiplier}x)
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Select value={egressFilter} onValueChange={setEgressFilter}>
              <SelectTrigger className="h-9 w-32">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部出口' : 'All Egress'}</SelectItem>
                {EGRESS_MODES.map((m) => (
                  <SelectItem key={m} value={m}>
                    {m}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          {/* Sub2API Batch Operations Bar */}
          {selectedIds.size > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/25 bg-[var(--active)]/60 px-3.5 py-2">
              <div className="flex items-center gap-2 text-xs font-medium text-[var(--active-fg)]">
                <span>
                  {zh ? `已选择 ${selectedIds.size} 个账号` : `${selectedIds.size} accounts selected`}
                </span>
                <Button
                  size="xs"
                  variant="ghost"
                  onClick={() => setSelectedIds(new Set())}
                  className="h-6 text-xs"
                >
                  {zh ? '清空' : 'Clear'}
                </Button>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <Button
                  size="xs"
                  variant="outline"
                  disabled={batchBusy}
                  onClick={() => void handleBatch('enable')}
                >
                  {zh ? '批量启用' : 'Enable'}
                </Button>
                <Button
                  size="xs"
                  variant="outline"
                  disabled={batchBusy}
                  onClick={() => void handleBatch('disable')}
                >
                  {zh ? '批量禁用' : 'Disable'}
                </Button>
                <div className="flex items-center gap-1">
                  <Select value={batchGroup} onValueChange={setBatchGroup}>
                    <SelectTrigger className="h-6 w-32 bg-card text-xs">
                      <SelectValue placeholder={zh ? '切换分组...' : 'Set group...'} />
                    </SelectTrigger>
                    <SelectContent>
                      {groups.map((g) => (
                        <SelectItem key={g.id} value={g.id} className="text-xs">
                          {g.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  {batchGroup && (
                    <Button
                      size="xs"
                      disabled={batchBusy}
                      onClick={() => void handleBatch('set_group', batchGroup)}
                    >
                      {zh ? '应用' : 'Apply'}
                    </Button>
                  )}
                </div>
                {samplerAvailable && (
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={batchBusy}
                    onClick={() => void handleBatchSample()}
                  >
                    <RefreshCw className={`size-3 ${batchBusy ? 'animate-spin' : ''}`} />
                    {zh ? '批量采集配额' : 'Sample Quota'}
                  </Button>
                )}
              </div>
            </div>
          )}

          {/* Account Table */}
          {filtered.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-14 text-center">
              <Server className="size-8 text-muted-foreground/50" />
              <p className="text-sm text-muted-foreground">
                {zh ? '暂无符合条件的账号' : 'No matching accounts'}
              </p>
            </div>
          ) : (
            <div className="rounded-lg border border-border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-10">
                      <Checkbox
                        checked={allSelected}
                        onCheckedChange={toggleSelectAll}
                        aria-label="Select all"
                      />
                    </TableHead>
                    <TableHead>{zh ? '账号信息' : 'Account'}</TableHead>
                    <TableHead>{zh ? '分组 / 出口' : 'Group & Egress'}</TableHead>
                    <TableHead>{zh ? '状态 / 调度' : 'Status'}</TableHead>
                    <TableHead>{zh ? '并发 / 优先级' : 'Capacity'}</TableHead>
                    <TableHead className="min-w-44">{zh ? '实时配额' : 'Live Quota'}</TableHead>
                    <TableHead>{t('modelsLabel')}</TableHead>
                    <TableHead className="text-right">{zh ? '操作' : 'Actions'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filtered.map((c) => {
                    const isRevoked = c.status === 'revoked';
                    const backoff = isBackoffActive(c, nowSec);
                    const grp = groupMap.get(c.group_id);
                    const snapshots = (c.latest_quota?.snapshots ?? []).filter((s) => !s.disabled);

                    return (
                      <TableRow key={c.id} className={isRevoked ? 'opacity-60' : undefined}>
                        <TableCell>
                          <Checkbox
                            disabled={isRevoked}
                            checked={selectedIds.has(c.id)}
                            onCheckedChange={() => toggleSelect(c.id)}
                            aria-label={`Select ${c.alias_name}`}
                          />
                        </TableCell>

                        {/* Account Identity */}
                        <TableCell>
                          <div className="flex flex-col gap-0.5">
                            <div className="flex items-center gap-1.5">
                              <span className="font-medium">{c.alias_name}</span>
                              <Badge variant="outline" className="h-4 px-1 font-mono text-[10px]">
                                {c.provider || 'agy'}
                              </Badge>
                              <span className="font-mono text-[10px] text-muted-foreground">
                                v{c.version}
                              </span>
                            </div>
                            <span className="text-xs text-muted-foreground">{c.alias_email}</span>
                          </div>
                        </TableCell>

                        {/* Group & Egress */}
                        <TableCell>
                          <div className="flex flex-col gap-1">
                            <Badge variant="secondary" className="w-fit text-[11px]">
                              {grp ? `${grp.name} (${grp.multiplier}x)` : c.group_id}
                            </Badge>
                            <span className="font-mono text-[11px] text-muted-foreground">
                              {c.egress_mode || 'direct'}
                            </span>
                          </div>
                        </TableCell>

                        {/* Status + Inline Quick Toggle */}
                        <TableCell>
                          <div className="flex flex-col gap-1.5">
                            <div className="flex items-center gap-2">
                              {!isRevoked && c.status !== 'reauth' && (
                                <Switch
                                  checked={c.status === 'active'}
                                  disabled={togglingId === c.id}
                                  onCheckedChange={(checked) => void handleQuickToggle(c, checked)}
                                  aria-label={`Toggle ${c.alias_name}`}
                                />
                              )}
                              <Badge
                                variant={
                                  c.status === 'active'
                                    ? backoff || c.quota_state === 'exhausted'
                                      ? 'warning'
                                      : 'success'
                                    : c.status === 'reauth'
                                      ? 'warning'
                                      : 'destructive'
                                }
                              >
                                {c.status}
                              </Badge>
                            </div>
                            {backoff && (
                              <span className="flex items-center gap-1 text-[11px] text-warning">
                                <Clock className="size-3" />
                                {zh ? '冷却中' : 'Backoff'} ({Math.max(1, Math.ceil(((c.backoff_until ?? 0) - nowSec) / 60))}m)
                              </span>
                            )}
                            {c.quota_state === 'exhausted' && (
                              <span className="text-[11px] font-medium text-destructive">
                                {zh ? '配额耗尽' : 'Exhausted'}
                              </span>
                            )}
                          </div>
                        </TableCell>

                        {/* Concurrency & Priority */}
                        <TableCell>
                          <div className="flex flex-col gap-0.5 font-mono text-xs">
                            <span>
                              {zh ? '并发' : 'Conc'}: <strong>{c.max_concurrency}</strong>
                            </span>
                            <span className="text-[11px] text-muted-foreground">
                              P{c.priority ?? 0}
                            </span>
                          </div>
                        </TableCell>

                        {/* Sub2API Inline Quota Progress Bars */}
                        <TableCell>
                          {snapshots.length === 0 ? (
                            <button
                              type="button"
                              onClick={() => setQuotaCred(c)}
                              className="text-xs text-muted-foreground hover:text-primary hover:underline"
                            >
                              {zh ? '暂无配额观测' : 'No quota data'}
                            </button>
                          ) : (
                            <button
                              type="button"
                              onClick={() => setQuotaCred(c)}
                              className="flex w-full max-w-48 flex-col gap-1.5 text-left"
                            >
                              {snapshots.slice(0, 2).map((s, idx) => {
                                const frac = rationalToNumber(s.remaining);
                                const pct = frac != null ? Math.round(Math.max(0, Math.min(1, frac)) * 100) : 0;
                                const winLabel = s.window_kind || s.window || s.limit_id || s.limit || `W${idx + 1}`;
                                return (
                                  <div key={`${winLabel}-${idx}`} className="space-y-0.5">
                                    <div className="flex items-center justify-between text-[11px]">
                                      <span className="truncate font-medium text-muted-foreground">
                                        {winLabel}
                                      </span>
                                      <span className="font-mono font-medium">
                                        {formatPercentFromFraction(s.remaining, 0)}
                                      </span>
                                    </div>
                                    <Progress
                                      value={pct}
                                      className="h-1.5"
                                      indicatorClassName={progressTone(pct)}
                                    />
                                    {s.reset_at && (
                                      <div className="truncate text-[10px] text-muted-foreground">
                                        {formatResetCountdown(s.reset_at, Date.now(), locale)}
                                      </div>
                                    )}
                                  </div>
                                );
                              })}
                            </button>
                          )}
                        </TableCell>

                        {/* Model Whitelist (CompactModelList preserves <details>/<summary> for tests) */}
                        <TableCell>
                          <CompactModelList models={c.models ?? []} />
                        </TableCell>

                        {/* Actions */}
                        <TableCell className="text-right">
                          <div className="flex items-center justify-end gap-1">
                            {!isRevoked && samplerAvailable && (
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                disabled={samplingId === c.id || c.status !== 'active'}
                                onClick={() => void handleQuickSample(c)}
                                title={zh ? '立即采集配额' : 'Sample Quota Now'}
                                className="size-7"
                              >
                                <RefreshCw
                                  className={`size-3.5 ${samplingId === c.id ? 'animate-spin' : ''}`}
                                />
                              </Button>
                            )}
                            {!isRevoked && (
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                onClick={() => openEdit(c)}
                                title={zh ? '编辑账号' : 'Edit Account'}
                                className="size-7"
                              >
                                <Pencil className="size-3.5" />
                              </Button>
                            )}
                            <DropdownMenu>
                              <DropdownMenuTrigger asChild>
                                <Button variant="ghost" size="icon-sm" className="size-7">
                                  <MoreHorizontal className="size-4" />
                                </Button>
                              </DropdownMenuTrigger>
                              <DropdownMenuContent align="end" className="w-44">
                                <DropdownMenuItem onClick={() => setQuotaCred(c)}>
                                  <Activity className="size-4" />
                                  {zh ? '配额历史明细' : 'Quota History'}
                                </DropdownMenuItem>
                                <DropdownMenuItem onClick={() => setEstCred(c)}>
                                  <BarChart3 className="size-4" />
                                  {zh ? '订阅价值估算' : 'Value Estimates'}
                                </DropdownMenuItem>
                                {!isRevoked && (
                                  <DropdownMenuItem onClick={() => onManageQuota(c.id)}>
                                    <Gauge className="size-4" />
                                    {zh ? '管理配额分组' : 'Quota Groups'}
                                  </DropdownMenuItem>
                                )}
                                {!isRevoked && (
                                  <>
                                    <DropdownMenuSeparator />
                                    <DropdownMenuItem
                                      onClick={() => setDeleteTarget(c)}
                                      className="text-destructive focus:text-destructive"
                                    >
                                      <Trash2 className="size-4" />
                                      {zh ? '吊销/删除账号' : 'Revoke Account'}
                                    </DropdownMenuItem>
                                  </>
                                )}
                              </DropdownMenuContent>
                            </DropdownMenu>
                          </div>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Add Account Modal (OAuth + Manual) */}
      <AddAccountModal
        open={addOpen}
        onOpenChange={setAddOpen}
        groups={groups}
        oauthAvailable={oauthAvailable}
        csrf={csrf}
        onRefresh={onRefresh}
      />

      {/* Edit Account Modal */}
      <Dialog open={Boolean(editTarget)} onOpenChange={(o) => !o && setEditTarget(null)}>
        <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{zh ? '编辑账号配置' : 'Edit Account'}</DialogTitle>
            <DialogDescription className="font-mono text-xs">{editTarget?.id}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleEditSubmit} className="space-y-3.5">
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{zh ? '账号别名' : 'Alias Name'}</Label>
                <Input required value={editAlias} onChange={(e) => setEditAlias(e.target.value)} />
              </div>
              <div className="space-y-1.5">
                <Label>{zh ? '邮箱备注' : 'Alias Email'}</Label>
                <Input required value={editEmail} onChange={(e) => setEditEmail(e.target.value)} />
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{zh ? '计费分组' : 'Billing Group'}</Label>
                <Select value={editGroup} onValueChange={setEditGroup}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {groups.map((g) => (
                      <SelectItem key={g.id} value={g.id}>
                        {g.name} ({g.multiplier}x)
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{zh ? '状态' : 'Status'}</Label>
                <Select value={editStatus} onValueChange={setEditStatus}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {CRED_STATUSES.map((s) => (
                      <SelectItem key={s} value={s}>
                        {s}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-3">
              <div className="space-y-1.5">
                <Label>{zh ? '出口模式' : 'Egress'}</Label>
                <Select value={editEgress} onValueChange={setEditEgress}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {EGRESS_MODES.map((m) => (
                      <SelectItem key={m} value={m}>
                        {m}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{zh ? '最大并发' : 'Concurrency'}</Label>
                <Input
                  type="number"
                  min={1}
                  max={1000}
                  required
                  value={editConcurrency}
                  onChange={(e) => setEditConcurrency(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label>{zh ? '调度优先级' : 'Priority'}</Label>
                <Input
                  type="number"
                  value={editPriority}
                  onChange={(e) => setEditPriority(e.target.value)}
                />
              </div>
            </div>

            {editEgress !== 'direct' && (
              <div className="space-y-1.5">
                <Label>{zh ? '更新代理地址（留空保留原值）' : 'Update Proxy URL (blank keeps current)'}</Label>
                <Input
                  value={editProxy}
                  onChange={(e) => setEditProxy(e.target.value)}
                  placeholder="http://user:pass@host:port"
                  className="font-mono text-xs"
                />
              </div>
            )}

            <ModelWhitelistEditor value={editModels} onChange={setEditModels} />

            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setEditTarget(null)}>
                {zh ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={editSubmitting || !validModels(editModels)}>
                {editSubmitting && <Loader2 className="size-4 animate-spin" />}
                {zh ? '保存更改' : 'Save'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete/Revoke Confirmation */}
      <AlertDialog open={Boolean(deleteTarget)} onOpenChange={(o) => !o && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{zh ? '确认吊销该账号？' : 'Revoke Account?'}</AlertDialogTitle>
            <AlertDialogDescription>
              {zh
                ? `吊销「${deleteTarget?.alias_name}」后，系统将清除其密钥并移出调度池，无法恢复。`
                : `Revoking "${deleteTarget?.alias_name}" removes its secrets and takes it out of the pool permanently.`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{zh ? '取消' : 'Cancel'}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => void handleDeleteConfirm()}
              disabled={deleteSubmitting}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {deleteSubmitting && <Loader2 className="size-4 animate-spin" />}
              {zh ? '确认吊销' : 'Revoke'}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Lazy-loaded Quota History & Valuation Modals */}
      <Suspense fallback={null}>
        {quotaCred && (
          <QuotaViewerModal credential={quotaCred} onClose={() => setQuotaCred(null)} />
        )}
        {estCred && (
          <EstimatesViewerModal credential={estCred} onClose={() => setEstCred(null)} />
        )}
      </Suspense>
    </div>
  );
}
