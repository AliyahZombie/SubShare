import { useMemo, useState, type FormEvent } from 'react';
import { Layers, Loader2, Lock, Pencil, Plus } from 'lucide-react';
import { toast } from 'sonner';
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
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { api, ApiError, type BillingGroupRow, type CredentialRow } from '../api';
import { useI18n } from '../i18n';

interface GroupsPanelProps {
  groups: BillingGroupRow[];
  credentials: CredentialRow[];
  csrf: string;
  onRefresh: () => Promise<void>;
}

export function GroupsPanel({ groups, credentials, csrf, onRefresh }: GroupsPanelProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [id, setId] = useState('');
  const [name, setName] = useState('');
  const [multiplier, setMultiplier] = useState('1.0');
  const [saving, setSaving] = useState(false);

  const credCountByGroup = useMemo(() => {
    const m = new Map<string, number>();
    for (const c of credentials) {
      if (c.status === 'revoked') continue;
      m.set(c.group_id, (m.get(c.group_id) ?? 0) + 1);
    }
    return m;
  }, [credentials]);

  function openCreate() {
    setEditingId(null);
    setId('');
    setName('');
    setMultiplier('1.0');
    setDialogOpen(true);
  }

  function openEdit(g: BillingGroupRow) {
    setEditingId(g.id);
    setId(g.id);
    setName(g.name);
    setMultiplier(g.multiplier);
    setDialogOpen(true);
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setSaving(true);
    try {
      await api.saveGroup({ id: id.trim(), name: name.trim(), multiplier: multiplier.trim() }, csrf);
      toast.success(zh ? '计费分组已保存' : 'Billing group saved');
      setDialogOpen(false);
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="text-lg">{zh ? '计费分组与倍率' : 'Billing Groups & Multipliers'}</CardTitle>
            <CardDescription>
              {zh
                ? '为不同上游账号分组配置独立计费倍率（类似 New API 分组倍率）。默认分组 default 固定为 1.0x 不可修改。'
                : 'Configure independent billing multipliers per upstream group. The default group is immutable at 1.0x.'}
            </CardDescription>
          </div>
          <Button onClick={openCreate}>
            <Plus className="size-4" />
            {zh ? '新增分组' : 'Add Group'}
          </Button>
        </CardHeader>

        <CardContent>
          {groups.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-center">
              <Layers className="size-8 text-muted-foreground/50" />
              <p className="text-sm text-muted-foreground">{zh ? '暂无计费分组' : 'No billing groups'}</p>
            </div>
          ) : (
            <div className="rounded-lg border border-border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{zh ? '分组 ID' : 'Group ID'}</TableHead>
                    <TableHead>{zh ? '显示名称' : 'Name'}</TableHead>
                    <TableHead>{zh ? '计费倍率' : 'Multiplier'}</TableHead>
                    <TableHead>{zh ? '绑定账号数' : 'Accounts'}</TableHead>
                    <TableHead>{zh ? '版本' : 'Version'}</TableHead>
                    <TableHead className="text-right">{zh ? '操作' : 'Actions'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {groups.map((g) => {
                    const isDefault = g.id === 'default';
                    const count = credCountByGroup.get(g.id) ?? 0;
                    return (
                      <TableRow key={g.id}>
                        <TableCell>
                          <div className="flex items-center gap-2">
                            <code className="font-mono text-xs font-medium">{g.id}</code>
                            {isDefault && (
                              <Badge variant="outline" className="gap-1 text-[10px]">
                                <Lock className="size-2.5" />
                                {zh ? '内置' : 'Built-in'}
                              </Badge>
                            )}
                          </div>
                        </TableCell>
                        <TableCell className="font-medium">{g.name}</TableCell>
                        <TableCell>
                          <Badge variant={g.multiplier === '1' || g.multiplier === '1.0' ? 'secondary' : 'info'} className="font-mono">
                            {g.multiplier}x
                          </Badge>
                        </TableCell>
                        <TableCell className="font-mono text-xs">{count}</TableCell>
                        <TableCell className="font-mono text-xs text-muted-foreground">v{g.version}</TableCell>
                        <TableCell className="text-right">
                          {isDefault ? (
                            <span className="text-xs text-muted-foreground">{zh ? '只读' : 'Read-only'}</span>
                          ) : (
                            <Button variant="ghost" size="sm" onClick={() => openEdit(g)} className="h-7 px-2 text-xs">
                              <Pencil className="size-3.5" />
                              {zh ? '编辑' : 'Edit'}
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

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>
              {editingId ? (zh ? '编辑计费分组' : 'Edit Billing Group') : zh ? '新增计费分组' : 'Create Billing Group'}
            </DialogTitle>
            <DialogDescription>
              {zh ? '倍率必须为正数（如 0.5、1.0、1.5）。' : 'Multiplier must be a positive decimal (e.g. 0.5, 1.0, 1.5).'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSubmit} className="space-y-4">
            <div className="space-y-2">
              <Label>{zh ? '分组 ID' : 'Group ID'}</Label>
              <Input
                required
                disabled={Boolean(editingId)}
                value={id}
                onChange={(e) => setId(e.target.value)}
                placeholder="vip-pool"
                className="font-mono"
              />
            </div>
            <div className="space-y-2">
              <Label>{zh ? '分组名称' : 'Display Name'}</Label>
              <Input
                required
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={zh ? '高速特权池' : 'Priority Pool'}
              />
            </div>
            <div className="space-y-2">
              <Label>{zh ? '计费倍率' : 'Multiplier'}</Label>
              <Input
                required
                value={multiplier}
                onChange={(e) => setMultiplier(e.target.value)}
                placeholder="1.25"
                className="font-mono"
              />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setDialogOpen(false)}>
                {zh ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={saving}>
                {saving && <Loader2 className="size-4 animate-spin" />}
                {zh ? '保存' : 'Save'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}
