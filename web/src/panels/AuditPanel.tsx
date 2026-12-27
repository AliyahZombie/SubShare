import { useMemo, useState } from 'react';
import { Loader2, Search, ShieldCheck } from 'lucide-react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { api, ApiError, formatUtcTime, type AuditRow } from '../api';
import { useI18n } from '../i18n';

interface AuditPanelProps {
  initialAudit: AuditRow[];
}

export function AuditPanel({ initialAudit }: AuditPanelProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  const [rows, setRows] = useState<AuditRow[]>(initialAudit);
  const [nextBefore, setNextBefore] = useState<string | null>(null);
  const [loadedFromApi, setLoadedFromApi] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [search, setSearch] = useState('');

  const displayRows = loadedFromApi ? rows : initialAudit;

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return displayRows;
    return displayRows.filter((r) =>
      `${r.actor_id} ${r.action} ${r.target_id}`.toLowerCase().includes(q)
    );
  }, [displayRows, search]);

  async function loadPage(cursor?: string) {
    setLoadingMore(true);
    try {
      const res = await api.getAdminAudit(cursor, 100);
      const mapped: AuditRow[] = (res.events ?? []).map((e) => ({
        actor_id: e.actor_id ?? '',
        action: e.action,
        target_id: e.target_id,
        created_at: e.created_at,
      }));
      setRows((prev) => (cursor ? [...prev, ...mapped] : mapped));
      setNextBefore(res.next_before || null);
      setLoadedFromApi(true);
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setLoadingMore(false);
    }
  }

  return (
    <Card>
      <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <CardTitle className="text-lg">{zh ? '系统审计日志' : 'Audit Logs'}</CardTitle>
          <CardDescription>
            {zh
              ? '记录所有管理员敏感操作：用户创建/权限变更、资金调账、凭证变更与 OAuth 导入。'
              : 'Immutable record of admin actions: user changes, wallet adjustments, credentials, and OAuth.'}
          </CardDescription>
        </div>
        <Button variant="outline" size="sm" disabled={loadingMore} onClick={() => void loadPage()}>
          {loadingMore && <Loader2 className="size-3.5 animate-spin" />}
          {zh ? '加载完整分页' : 'Reload Paginated'}
        </Button>
      </CardHeader>

      <CardContent className="space-y-4">
        <div className="relative max-w-sm">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={zh ? '搜索操作类型 / 操作者 / 目标 ID...' : 'Search action / actor / target...'}
            className="h-9 pl-9"
          />
        </div>

        {filtered.length === 0 ? (
          <div className="flex flex-col items-center justify-center gap-2 py-12 text-center">
            <ShieldCheck className="size-8 text-muted-foreground/50" />
            <p className="text-sm text-muted-foreground">{zh ? '暂无审计记录' : 'No audit events'}</p>
          </div>
        ) : (
          <div className="rounded-lg border border-border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{zh ? '时间' : 'Time'}</TableHead>
                  <TableHead>{zh ? '操作类型' : 'Action'}</TableHead>
                  <TableHead>{zh ? '操作者 ID' : 'Actor'}</TableHead>
                  <TableHead>{zh ? '目标 ID' : 'Target'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filtered.map((r, idx) => (
                  <TableRow key={`${r.created_at}-${r.action}-${r.target_id}-${idx}`}>
                    <TableCell className="whitespace-nowrap text-xs text-muted-foreground">
                      {formatUtcTime(r.created_at)}
                    </TableCell>
                    <TableCell>
                      <Badge variant="secondary" className="font-mono text-[11px]">
                        {r.action}
                      </Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground">
                      {r.actor_id || 'system'}
                    </TableCell>
                    <TableCell className="font-mono text-xs">{r.target_id || '—'}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}

        {nextBefore && (
          <div className="flex justify-center pt-2">
            <Button variant="outline" size="sm" disabled={loadingMore} onClick={() => void loadPage(nextBefore)}>
              {loadingMore && <Loader2 className="size-3.5 animate-spin" />}
              {zh ? '加载更多历史记录' : 'Load More'}
            </Button>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
