import { useMemo, useState } from 'react';
import { Lock, Search, Wallet } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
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
  formatNanosFixed,
  formatSignedNanosFixed,
  formatUtcTime,
  type LedgerEntry,
  type WalletBalance,
} from '../api';
import { useI18n } from '../i18n';

interface LedgerPanelProps {
  ledger: LedgerEntry[];
  balance?: WalletBalance;
}

export function LedgerPanel({ ledger, balance }: LedgerPanelProps) {
  const { locale } = useI18n();
  const zh = locale === 'zh';

  const [search, setSearch] = useState('');
  const [kindFilter, setKindFilter] = useState<'all' | 'credit' | 'debit'>('all');

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return ledger.filter((e) => {
      const isDebit = e.delta_nanos.startsWith('-');
      if (kindFilter === 'debit' && !isDebit) return false;
      if (kindFilter === 'credit' && isDebit) return false;
      if (q) {
        const hay = `${e.reason} ${e.idempotency_key} ${e.id}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [ledger, search, kindFilter]);

  const currency = balance?.currency ?? ledger[0]?.currency ?? 'CNY';

  return (
    <div className="space-y-4">
      {/* Wallet Summary Banner */}
      {balance && (
        <div className="grid gap-4 sm:grid-cols-3">
          <Card>
            <CardHeader className="flex flex-row items-center justify-between pb-2">
              <CardTitle className="text-xs font-medium text-muted-foreground">
                {zh ? '当前可用余额' : 'Available Balance'}
              </CardTitle>
              <Wallet className="size-4 text-primary" />
            </CardHeader>
            <CardContent>
              <div className="text-2xl font-bold">
                {formatNanosFixed(balance.available_nanos, currency, 2)}
              </div>
            </CardContent>
          </Card>
          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="text-xs font-medium text-muted-foreground">
                {zh ? '已入账余额' : 'Posted Balance'}
              </CardTitle>
            </CardHeader>
            <CardContent>
              <div className="text-2xl font-bold">
                {formatNanosFixed(balance.posted_nanos, currency, 2)}
              </div>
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
              <div className="text-2xl font-bold">
                {formatNanosFixed(balance.open_holds_nanos, currency, 2)}
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle className="text-lg">{zh ? '钱包账本明细' : 'Wallet Ledger'}</CardTitle>
          <CardDescription>
            {zh
              ? '只追加不可变账本记录，所有充值、调账与推理扣费均按精确有理数入账。'
              : 'Append-only immutable wallet ledger with exact rational settlement.'}
          </CardDescription>
        </CardHeader>

        <CardContent className="space-y-4">
          <div className="flex flex-wrap items-center gap-2.5">
            <div className="relative min-w-52 flex-1 sm:max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={zh ? '搜索摘要 / 幂等键...' : 'Search reason / idempotency key...'}
                className="h-9 pl-9"
              />
            </div>

            <Select value={kindFilter} onValueChange={(v) => setKindFilter(v as typeof kindFilter)}>
              <SelectTrigger className="h-9 w-32">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{zh ? '全部类型' : 'All Types'}</SelectItem>
                <SelectItem value="credit">{zh ? '入账 / 充值' : 'Credits'}</SelectItem>
                <SelectItem value="debit">{zh ? '扣费 / 消费' : 'Debits'}</SelectItem>
              </SelectContent>
            </Select>
          </div>

          {filtered.length === 0 ? (
            <p className="py-12 text-center text-sm text-muted-foreground">
              {zh ? '暂无匹配的账本记录' : 'No matching ledger entries'}
            </p>
          ) : (
            <div className="rounded-lg border border-border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{zh ? '时间' : 'Time'}</TableHead>
                    <TableHead>{zh ? '变动金额' : 'Delta'}</TableHead>
                    <TableHead>{zh ? '变动后余额' : 'Balance After'}</TableHead>
                    <TableHead>{zh ? '原因 / 摘要' : 'Reason'}</TableHead>
                    <TableHead>{zh ? '幂等键' : 'Idempotency Key'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filtered.map((entry) => {
                    const isDebit = entry.delta_nanos.startsWith('-');
                    return (
                      <TableRow key={entry.id}>
                        <TableCell className="whitespace-nowrap text-xs text-muted-foreground">
                          {formatUtcTime(entry.created_at)}
                        </TableCell>
                        <TableCell>
                          <Badge variant={isDebit ? 'secondary' : 'success'} className="font-mono text-xs">
                            {formatSignedNanosFixed(entry.delta_nanos, entry.currency, 2)}
                          </Badge>
                        </TableCell>
                        <TableCell className="font-mono text-xs">
                          {formatNanosFixed(entry.after_nanos, entry.currency, 2)}
                        </TableCell>
                        <TableCell className="max-w-xs truncate text-sm">
                          {entry.reason || '—'}
                        </TableCell>
                        <TableCell className="max-w-44 truncate font-mono text-xs text-muted-foreground">
                          {entry.idempotency_key || '—'}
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
    </div>
  );
}
