import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { Check, Copy, KeyRound, Loader2, Plus, Search, Trash2 } from 'lucide-react';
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
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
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
import { api, ApiError, formatUtcTime, type AdminUserRow, type APIKey } from '../api';
import { useI18n } from '../i18n';

interface ApiKeysPanelProps {
  isRoot: boolean;
  users: AdminUserRow[];
  currentUserId: string;
  initialUserId?: string;
  csrf: string;
}

export function ApiKeysPanel({
  isRoot,
  users,
  currentUserId,
  initialUserId,
  csrf,
}: ApiKeysPanelProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const [selectedUserId, setSelectedUserId] = useState(initialUserId || currentUserId);
  const [keys, setKeys] = useState<APIKey[]>([]);
  const [loading, setLoading] = useState(true);
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'revoked'>('all');

  // Create token modal
  const [createOpen, setCreateOpen] = useState(false);
  const [label, setLabel] = useState('');
  const [creating, setCreating] = useState(false);
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  // Revoke confirm
  const [revokeTarget, setRevokeTarget] = useState<APIKey | null>(null);
  const [revoking, setRevoking] = useState(false);

  useEffect(() => {
    if (initialUserId) {
      setSelectedUserId(initialUserId);
    }
  }, [initialUserId]);

  const targetUserParam = isRoot && selectedUserId !== currentUserId ? selectedUserId : undefined;

  const loadKeys = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.getAPIKeys(targetUserParam);
      setKeys(res.keys ?? []);
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setLoading(false);
    }
  }, [targetUserParam, t]);

  useEffect(() => {
    void loadKeys();
  }, [loadKeys]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return keys.filter((k) => {
      const isRevoked = Boolean(k.revoked_at);
      if (statusFilter === 'active' && isRevoked) return false;
      if (statusFilter === 'revoked' && !isRevoked) return false;
      if (q && !k.label.toLowerCase().includes(q) && !k.prefix.toLowerCase().includes(q) && !k.id.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });
  }, [keys, search, statusFilter]);

  const activeCount = useMemo(() => keys.filter((k) => !k.revoked_at).length, [keys]);

  async function handleCreate(e: FormEvent) {
    e.preventDefault();
    if (!label.trim()) return;
    setCreating(true);
    try {
      const res = await api.createAPIKey(label.trim(), csrf, targetUserParam);
      setCreatedSecret(res.api_key);
      setCopiedSecret(false);
      setLabel('');
      toast.success(zh ? '令牌已创建，请立即保存明文密钥' : 'API token created — copy it now');
      await loadKeys();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setCreating(false);
    }
  }

  async function handleRevoke() {
    if (!revokeTarget) return;
    setRevoking(true);
    try {
      await api.revokeAPIKey(revokeTarget.id, csrf, targetUserParam);
      toast.success(zh ? '令牌已吊销' : 'API token revoked');
      setRevokeTarget(null);
      await loadKeys();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setRevoking(false);
    }
  }

  async function copyText(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedSecret(true);
      toast.success(zh ? '已复制到剪贴板' : 'Copied to clipboard');
      setTimeout(() => setCopiedSecret(false), 2000);
    } catch {
      toast.error(zh ? '复制失败，请手动复制' : 'Copy failed');
    }
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="text-lg">{zh ? '令牌管理' : 'API Tokens'}</CardTitle>
            <CardDescription>
              {zh
                ? `共 ${keys.length} 个令牌，其中 ${activeCount} 个有效。令牌仅用于客户端/CLI 推理转发，不具备管理后台权限。`
                : `${keys.length} total tokens (${activeCount} active). Client-only scope for CLI and Desktop forwarding.`}
            </CardDescription>
          </div>
          <Button
            onClick={() => {
              setCreatedSecret(null);
              setLabel('');
              setCreateOpen(true);
            }}
          >
            <Plus className="size-4" />
            {zh ? '添加令牌' : 'Create Token'}
          </Button>
        </CardHeader>

        <CardContent className="space-y-4">
          {/* New API Filter Toolbar */}
          <div className="flex flex-wrap items-center gap-2.5">
            <div className="relative min-w-52 flex-1 sm:max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={zh ? '搜索名称 / 前缀 / ID...' : 'Search label / prefix / ID...'}
                className="h-9 pl-9"
              />
            </div>

            <Select value={statusFilter} onValueChange={(v) => setStatusFilter(v as typeof statusFilter)}>
              <SelectTrigger className="h-9 w-32">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部状态' : 'All Status'}</SelectItem>
                <SelectItem value="active">{zh ? '有效' : 'Active'}</SelectItem>
                <SelectItem value="revoked">{zh ? '已吊销' : 'Revoked'}</SelectItem>
              </SelectContent>
            </Select>

            {isRoot && users.length > 0 && (
              <Select value={selectedUserId} onValueChange={setSelectedUserId}>
                <SelectTrigger className="h-9 w-48">
                  <SelectValue placeholder={zh ? '选择所属用户' : 'Select user'} />
                </SelectTrigger>
                <SelectContent>
                  {users.map((u) => (
                    <SelectItem key={u.id} value={u.id}>
                      {u.username} {u.id === currentUserId ? (zh ? '(我)' : '(me)') : ''}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </div>

          {/* Table */}
          {loading ? (
            <div className="flex items-center justify-center gap-2 py-12 text-sm text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
              {t('loading')}
            </div>
          ) : filtered.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-center">
              <KeyRound className="size-8 text-muted-foreground/50" />
              <p className="text-sm text-muted-foreground">
                {zh ? '暂无符合条件的令牌' : 'No API tokens found'}
              </p>
            </div>
          ) : (
            <div className="rounded-lg border border-border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{zh ? '名称' : 'Name'}</TableHead>
                    <TableHead>{zh ? '令牌前缀' : 'Prefix'}</TableHead>
                    <TableHead>{zh ? '状态' : 'Status'}</TableHead>
                    <TableHead>{zh ? '权限范围' : 'Scope'}</TableHead>
                    <TableHead>{zh ? '创建时间' : 'Created'}</TableHead>
                    <TableHead className="text-right">{zh ? '操作' : 'Actions'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filtered.map((k) => {
                    const revoked = Boolean(k.revoked_at);
                    return (
                      <TableRow key={k.id} className={revoked ? 'opacity-60' : undefined}>
                        <TableCell className="font-medium">{k.label || '—'}</TableCell>
                        <TableCell>
                          <code className="rounded bg-muted px-1.5 py-0.5 text-xs">{k.prefix}…</code>
                        </TableCell>
                        <TableCell>
                          <Badge variant={revoked ? 'destructive' : 'success'}>
                            {revoked ? (zh ? '已吊销' : 'Revoked') : zh ? '启用中' : 'Active'}
                          </Badge>
                        </TableCell>
                        <TableCell>
                          <Badge variant="outline" className="font-mono text-[11px]">
                            {k.scope}
                          </Badge>
                        </TableCell>
                        <TableCell className="text-xs text-muted-foreground">
                          {formatUtcTime(k.created_at)}
                        </TableCell>
                        <TableCell className="text-right">
                          {!revoked && (
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => setRevokeTarget(k)}
                              className="h-8 text-destructive hover:bg-destructive/10 hover:text-destructive"
                            >
                              <Trash2 className="size-3.5" />
                              {zh ? '吊销' : 'Revoke'}
                            </Button>
                          )}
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

      {/* Create Token Dialog */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{zh ? '创建新令牌' : 'Create API Token'}</DialogTitle>
            <DialogDescription>
              {zh
                ? '令牌完整密钥仅在创建成功后展示一次，请妥善保存。'
                : 'The full API key is only shown once after creation.'}
            </DialogDescription>
          </DialogHeader>

          {createdSecret ? (
            <div className="space-y-4">
              <div className="rounded-lg border border-success/30 bg-success-bg/60 p-3">
                <p className="mb-1.5 text-xs font-medium text-success">
                  {zh ? '请立即复制并保存您的 API 密钥：' : 'Copy and store your new API key:'}
                </p>
                <div className="flex items-center gap-2">
                  <code className="flex-1 break-all rounded bg-card px-2.5 py-2 text-xs text-foreground border border-border">
                    {createdSecret}
                  </code>
                  <Button size="icon-sm" variant="outline" onClick={() => void copyText(createdSecret)}>
                    {copiedSecret ? <Check className="size-4 text-success" /> : <Copy className="size-4" />}
                  </Button>
                </div>
              </div>
              <DialogFooter>
                <Button onClick={() => setCreateOpen(false)}>{zh ? '我已保存' : 'Done'}</Button>
              </DialogFooter>
            </div>
          ) : (
            <form onSubmit={handleCreate} className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="token-label">{zh ? '令牌名称 / 备注' : 'Token Label'}</Label>
                <Input
                  id="token-label"
                  required
                  value={label}
                  onChange={(e) => setLabel(e.target.value)}
                  placeholder={zh ? '例如：我的笔记本 CLI / Desktop' : 'e.g. Work Laptop CLI'}
                />
              </div>
              <DialogFooter>
                <Button type="button" variant="outline" onClick={() => setCreateOpen(false)}>
                  {zh ? '取消' : 'Cancel'}
                </Button>
                <Button type="submit" disabled={creating || !label.trim()}>
                  {creating && <Loader2 className="size-4 animate-spin" />}
                  {zh ? '生成令牌' : 'Generate'}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>

      {/* Revoke Confirmation */}
      <AlertDialog open={Boolean(revokeTarget)} onOpenChange={(o) => !o && setRevokeTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{zh ? '确认吊销令牌？' : 'Revoke API Token?'}</AlertDialogTitle>
            <AlertDialogDescription>
              {zh
                ? `吊销后，使用「${revokeTarget?.label || revokeTarget?.prefix}」的客户端将立即失去访问权限，且无法恢复。`
                : `Clients using "${revokeTarget?.label || revokeTarget?.prefix}" will immediately lose access.`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{zh ? '取消' : 'Cancel'}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => void handleRevoke()}
              disabled={revoking}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {revoking && <Loader2 className="size-4 animate-spin" />}
              {zh ? '确认吊销' : 'Revoke'}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
