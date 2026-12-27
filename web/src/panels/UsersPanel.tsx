import { useMemo, useState, type FormEvent } from 'react';
import {
  KeyRound,
  Loader2,
  LogOut,
  Plus,
  Search,
  Settings2,
  UserPlus,
  Wallet,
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
import { Switch } from '@/components/ui/switch';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { api, ApiError, formatNanosFixed, randomKey, type AdminUserRow } from '../api';
import { useI18n } from '../i18n';

interface UsersPanelProps {
  users: AdminUserRow[];
  csrf: string;
  onRefresh: () => Promise<void>;
  onViewKeys: (userId: string) => void;
}

const QUICK_DELTAS = ['10', '50', '100', '500', '-10'];

export function UsersPanel({ users, csrf, onRefresh, onViewKeys }: UsersPanelProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const [search, setSearch] = useState('');
  const [roleFilter, setRoleFilter] = useState<'all' | 'root' | 'user'>('all');
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'disabled'>('all');

  // Create user modal
  const [createOpen, setCreateOpen] = useState(false);
  const [newUsername, setNewUsername] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [creating, setCreating] = useState(false);

  // Adjust wallet modal
  const [adjustTarget, setAdjustTarget] = useState<AdminUserRow | null>(null);
  const [delta, setDelta] = useState('');
  const [reason, setReason] = useState('');
  const [idemKey, setIdemKey] = useState('');
  const [adjusting, setAdjusting] = useState(false);

  // Edit user role/status modal
  const [editTarget, setEditTarget] = useState<AdminUserRow | null>(null);
  const [editRole, setEditRole] = useState('user');
  const [editDisabled, setEditDisabled] = useState(false);
  const [savingEdit, setSavingEdit] = useState(false);

  // Revoke sessions confirm
  const [revokeTarget, setRevokeTarget] = useState<AdminUserRow | null>(null);
  const [revoking, setRevoking] = useState(false);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return users.filter((u) => {
      if (roleFilter !== 'all' && u.role !== roleFilter) return false;
      if (statusFilter === 'active' && u.disabled) return false;
      if (statusFilter === 'disabled' && !u.disabled) return false;
      if (q && !u.username.toLowerCase().includes(q) && !u.id.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });
  }, [users, search, roleFilter, statusFilter]);

  const stats = useMemo(() => {
    const rootCount = users.filter((u) => u.role === 'root').length;
    const disabledCount = users.filter((u) => u.disabled).length;
    return { total: users.length, active: users.length - disabledCount, rootCount, disabledCount };
  }, [users]);

  async function handleCreateUser(e: FormEvent) {
    e.preventDefault();
    setCreating(true);
    try {
      await api.createUser(newUsername.trim(), newPassword, csrf);
      toast.success(t('createUserSuccess'));
      setCreateOpen(false);
      setNewUsername('');
      setNewPassword('');
      await onRefresh();
    } catch (err) {
      if (err instanceof ApiError && err.code === 'conflict') {
        toast.error(t('createUserConflict'));
      } else if (err instanceof ApiError && err.code === 'invalid_input') {
        toast.error(t('createUserInvalid'));
      } else {
        const msg = err instanceof ApiError ? err.code : String(err);
        toast.error(`${t('errorPrefix')}${msg}`);
      }
    } finally {
      setCreating(false);
    }
  }

  function openAdjust(u: AdminUserRow) {
    setAdjustTarget(u);
    setDelta('50');
    setReason(zh ? '管理员充值' : 'Admin top-up');
    setIdemKey(randomKey('adj'));
  }

  async function handleAdjustSubmit(e: FormEvent) {
    e.preventDefault();
    if (!adjustTarget) return;
    setAdjusting(true);
    try {
      const res = await api.adjustWallet(
        adjustTarget.id,
        {
          delta: delta.trim(),
          currency: adjustTarget.currency || 'CNY',
          reason: reason.trim(),
          idempotency_key: idemKey.trim(),
        },
        csrf
      );
      toast.success(
        res.replayed
          ? zh
            ? '幂等重放：该笔调账已记录'
            : 'Idempotent replay: adjustment already applied'
          : zh
            ? '余额调整已入账'
            : 'Wallet adjustment posted'
      );
      setAdjustTarget(null);
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setAdjusting(false);
    }
  }

  function openEdit(u: AdminUserRow) {
    setEditTarget(u);
    setEditRole(u.role);
    setEditDisabled(u.disabled);
  }

  async function handleEditSubmit(e: FormEvent) {
    e.preventDefault();
    if (!editTarget) return;
    setSavingEdit(true);
    try {
      await api.updateUser(editTarget.id, { role: editRole, disabled: editDisabled }, csrf);
      toast.success(zh ? '用户信息已更新' : 'User updated');
      setEditTarget(null);
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setSavingEdit(false);
    }
  }

  async function handleRevokeSessions() {
    if (!revokeTarget) return;
    setRevoking(true);
    try {
      await api.revokeUserSessions(revokeTarget.id, csrf);
      toast.success(zh ? '已强制下线该用户所有会话' : 'All user sessions revoked');
      setRevokeTarget(null);
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setRevoking(false);
    }
  }

  return (
    <div className="space-y-4">
      {/* KPI strip */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '总用户数' : 'Total Users'}</div>
          <div className="mt-1 text-xl font-bold">{stats.total}</div>
        </Card>
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '正常启用' : 'Active'}</div>
          <div className="mt-1 text-xl font-bold text-success">{stats.active}</div>
        </Card>
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '管理员 (Root)' : 'Admins (Root)'}</div>
          <div className="mt-1 text-xl font-bold text-primary">{stats.rootCount}</div>
        </Card>
        <Card className="p-3.5">
          <div className="text-xs text-muted-foreground">{zh ? '已禁用' : 'Disabled'}</div>
          <div className="mt-1 text-xl font-bold text-destructive">{stats.disabledCount}</div>
        </Card>
      </div>

      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="text-lg">{zh ? '用户管理' : 'User Management'}</CardTitle>
            <CardDescription>
              {zh
                ? '管理平台账号、角色权限、禁用状态与钱包余额充值/调账。'
                : 'Manage user accounts, roles, status, sessions, and wallet balances.'}
            </CardDescription>
          </div>
          <Button onClick={() => setCreateOpen(true)}>
            <UserPlus className="size-4" />
            {t('createUser')}
          </Button>
        </CardHeader>

        <CardContent className="space-y-4">
          {/* Filter Bar */}
          <div className="flex flex-wrap items-center gap-2.5">
            <div className="relative min-w-52 flex-1 sm:max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={zh ? '搜索用户名 / ID...' : 'Search username / ID...'}
                className="h-9 pl-9"
              />
            </div>

            <Select value={roleFilter} onValueChange={(v) => setRoleFilter(v as typeof roleFilter)}>
              <SelectTrigger className="h-9 w-32">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部角色' : 'All Roles'}</SelectItem>
                <SelectItem value="root">Root</SelectItem>
                <SelectItem value="user">User</SelectItem>
              </SelectContent>
            </Select>

            <Select value={statusFilter} onValueChange={(v) => setStatusFilter(v as typeof statusFilter)}>
              <SelectTrigger className="h-9 w-32">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部状态' : 'All Status'}</SelectItem>
                <SelectItem value="active">{zh ? '正常' : 'Active'}</SelectItem>
                <SelectItem value="disabled">{zh ? '已禁用' : 'Disabled'}</SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div className="rounded-lg border border-border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{zh ? '用户' : 'User'}</TableHead>
                  <TableHead>{zh ? '角色' : 'Role'}</TableHead>
                  <TableHead>{zh ? '状态' : 'Status'}</TableHead>
                  <TableHead className="text-right">{zh ? '入账余额' : 'Posted Balance'}</TableHead>
                  <TableHead className="text-right">{zh ? '操作' : 'Actions'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filtered.map((u) => (
                  <TableRow key={u.id} className={u.disabled ? 'opacity-65' : undefined}>
                    <TableCell>
                      <div className="font-medium">{u.username}</div>
                      <code className="text-[11px] text-muted-foreground">{u.id}</code>
                    </TableCell>
                    <TableCell>
                      <Badge variant={u.role === 'root' ? 'info' : 'secondary'}>
                        {u.role === 'root' ? 'Root' : 'User'}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      <Badge variant={u.disabled ? 'destructive' : 'success'}>
                        {u.disabled ? (zh ? '已禁用' : 'Disabled') : zh ? '正常' : 'Active'}
                      </Badge>
                    </TableCell>
                    <TableCell className="text-right font-mono text-sm font-medium">
                      {formatNanosFixed(u.posted_nanos, u.currency || 'CNY', 2)}
                    </TableCell>
                    <TableCell className="text-right">
                      <div className="flex items-center justify-end gap-1">
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => openAdjust(u)}
                          className="h-7 px-2 text-xs"
                        >
                          <Wallet className="size-3.5 text-primary" />
                          {zh ? '充值/调账' : 'Adjust'}
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => openEdit(u)}
                          className="h-7 px-2 text-xs"
                        >
                          <Settings2 className="size-3.5" />
                          {zh ? '编辑' : 'Edit'}
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          onClick={() => onViewKeys(u.id)}
                          title={zh ? '查看令牌' : 'View API Tokens'}
                          className="size-7"
                        >
                          <KeyRound className="size-3.5" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          onClick={() => setRevokeTarget(u)}
                          title={zh ? '吊销全部会话' : 'Revoke Sessions'}
                          className="size-7 text-destructive hover:text-destructive"
                        >
                          <LogOut className="size-3.5" />
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </CardContent>
      </Card>

      {/* Create User Modal */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t('createUser')}</DialogTitle>
            <DialogDescription>{t('createUserHint')}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleCreateUser} className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="new-user-name">{t('username')}</Label>
              <Input
                id="new-user-name"
                required
                value={newUsername}
                onChange={(e) => setNewUsername(e.target.value)}
                placeholder="alice"
              />
              <p className="text-xs text-muted-foreground">{t('createUsernameHint')}</p>
            </div>
            <div className="space-y-2">
              <Label htmlFor="new-user-pass">{t('password')}</Label>
              <Input
                id="new-user-pass"
                type="password"
                required
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                placeholder="••••••••••••"
              />
              <p className="text-xs text-muted-foreground">{t('createPasswordHint')}</p>
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setCreateOpen(false)}>
                {zh ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={creating}>
                {creating && <Loader2 className="size-4 animate-spin" />}
                <Plus className="size-4" />
                {t('createUser')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Wallet Adjustment / Top-up Modal */}
      <Dialog open={Boolean(adjustTarget)} onOpenChange={(o) => !o && setAdjustTarget(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>
              {zh ? `余额充值 / 调账 — ${adjustTarget?.username}` : `Adjust Balance — ${adjustTarget?.username}`}
            </DialogTitle>
            <DialogDescription>
              {zh ? '当前入账余额：' : 'Current posted balance: '}
              <span className="font-mono font-medium text-foreground">
                {formatNanosFixed(adjustTarget?.posted_nanos, adjustTarget?.currency || 'CNY', 2)}
              </span>
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleAdjustSubmit} className="space-y-4">
            <div className="space-y-2">
              <Label>{zh ? `变动金额 (${adjustTarget?.currency || 'CNY'})` : `Amount (${adjustTarget?.currency || 'CNY'})`}</Label>
              <Input
                required
                value={delta}
                onChange={(e) => setDelta(e.target.value)}
                placeholder="50.00"
                className="font-mono"
              />
              <div className="flex flex-wrap gap-1.5">
                {QUICK_DELTAS.map((preset) => (
                  <Button
                    key={preset}
                    type="button"
                    size="xs"
                    variant="outline"
                    onClick={() => setDelta(preset)}
                    className="font-mono"
                  >
                    {preset.startsWith('-') ? preset : `+${preset}`}
                  </Button>
                ))}
              </div>
            </div>

            <div className="space-y-2">
              <Label>{zh ? '调账原因' : 'Reason'}</Label>
              <Input required value={reason} onChange={(e) => setReason(e.target.value)} />
            </div>

            <div className="space-y-2">
              <Label>{zh ? '幂等键 (Idempotency Key)' : 'Idempotency Key'}</Label>
              <Input required value={idemKey} onChange={(e) => setIdemKey(e.target.value)} className="font-mono text-xs" />
            </div>

            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setAdjustTarget(null)}>
                {zh ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={adjusting}>
                {adjusting && <Loader2 className="size-4 animate-spin" />}
                {zh ? '确认入账' : 'Post Adjustment'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Edit User Modal */}
      <Dialog open={Boolean(editTarget)} onOpenChange={(o) => !o && setEditTarget(null)}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>{zh ? `编辑用户 — ${editTarget?.username}` : `Edit User — ${editTarget?.username}`}</DialogTitle>
            <DialogDescription>
              {zh ? '修改角色或禁用状态将自动吊销该用户当前所有活跃会话。' : 'Changing role or disabled status revokes all active sessions.'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleEditSubmit} className="space-y-4">
            <div className="space-y-2">
              <Label>{zh ? '角色' : 'Role'}</Label>
              <Select value={editRole} onValueChange={setEditRole}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="user">User</SelectItem>
                  <SelectItem value="root">Root</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="flex items-center justify-between rounded-lg border border-border p-3">
              <div>
                <div className="text-sm font-medium">{zh ? '禁用该账号' : 'Disable Account'}</div>
                <div className="text-xs text-muted-foreground">
                  {zh ? '禁用后无法登录或发起推理' : 'Blocks login and inference requests'}
                </div>
              </div>
              <Switch checked={editDisabled} onCheckedChange={setEditDisabled} />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setEditTarget(null)}>
                {zh ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={savingEdit}>
                {savingEdit && <Loader2 className="size-4 animate-spin" />}
                {zh ? '保存更改' : 'Save'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Revoke Sessions Confirm */}
      <AlertDialog open={Boolean(revokeTarget)} onOpenChange={(o) => !o && setRevokeTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{zh ? '确认吊销全部会话？' : 'Revoke All Sessions?'}</AlertDialogTitle>
            <AlertDialogDescription>
              {zh
                ? `用户「${revokeTarget?.username}」的所有浏览器登录会话将被立即注销。`
                : `All browser sessions for "${revokeTarget?.username}" will be immediately terminated.`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{zh ? '取消' : 'Cancel'}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => void handleRevokeSessions()}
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
