import { useCallback, useEffect, useState, type FormEvent } from 'react';
import {
  Check,
  Copy,
  ExternalLink,
  KeyRound,
  Loader2,
  Plug,
  RefreshCw,
  XCircle,
} from 'lucide-react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  api,
  ApiError,
  type BillingGroupRow,
  type OAuthJobStatus,
} from '../api';
import { ModelWhitelistEditor, parseModels, validModels } from './ModelWhitelistEditor';
import { useI18n } from '../i18n';

interface AddAccountModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  groups: BillingGroupRow[];
  oauthAvailable: boolean;
  csrf: string;
  onRefresh: () => Promise<void>;
}

const EGRESS_MODES = ['direct', 'http', 'https', 'socks5'] as const;
const ACTIVE_STATES = new Set(['starting', 'awaiting_code', 'code_submitted']);
const JOB_STORAGE_KEY = 'subshare_active_oauth_job';

function jobBadgeVariant(state: string): 'success' | 'warning' | 'destructive' | 'info' | 'secondary' {
  if (state === 'complete' || state === 'succeeded') return 'success';
  if (ACTIVE_STATES.has(state)) return 'info';
  if (state === 'cancelled') return 'warning';
  if (state === 'failed' || state === 'timed_out') return 'destructive';
  return 'secondary';
}

export function AddAccountModal({
  open,
  onOpenChange,
  groups,
  oauthAvailable,
  csrf,
  onRefresh,
}: AddAccountModalProps) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  // OAuth form state
  const [alias, setAlias] = useState('');
  const [aliasEmail, setAliasEmail] = useState('');
  const [group, setGroup] = useState(groups[0]?.id || 'default');
  const [egress, setEgress] = useState<string>('direct');
  const [proxyUrl, setProxyUrl] = useState('');
  const [models, setModels] = useState('');
  const [job, setJob] = useState<OAuthJobStatus | null>(null);
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [polling, setPolling] = useState(false);
  const [copied, setCopied] = useState(false);

  // Manual import state
  const [mAlias, setMAlias] = useState('');
  const [mEmail, setMEmail] = useState('');
  const [mGroup, setMGroup] = useState(groups[0]?.id || 'default');
  const [mEgress, setMEgress] = useState<string>('direct');
  const [mProxy, setMProxy] = useState('');
  const [mConcurrency, setMConcurrency] = useState('2');
  const [mPriority, setMPriority] = useState('0');
  const [mAccessToken, setMAccessToken] = useState('');
  const [mRefreshToken, setMRefreshToken] = useState('');
  const [mModels, setMModels] = useState('');
  const [mBusy, setMBusy] = useState(false);

  useEffect(() => {
    if (groups.length > 0 && !groups.some((g) => g.id === group)) {
      setGroup(groups[0].id);
    }
    if (groups.length > 0 && !groups.some((g) => g.id === mGroup)) {
      setMGroup(groups[0].id);
    }
  }, [groups, group, mGroup]);

  // Restore active OAuth job from sessionStorage when modal opens
  useEffect(() => {
    if (!open || !oauthAvailable) return;
    let savedId = '';
    try {
      savedId = sessionStorage.getItem(JOB_STORAGE_KEY) || '';
    } catch {
      savedId = '';
    }
    if (!savedId) return;
    let cancelled = false;
    api
      .getOAuthJob(savedId)
      .then((res) => {
        if (!cancelled) setJob(res);
      })
      .catch(() => {
        try {
          sessionStorage.removeItem(JOB_STORAGE_KEY);
        } catch {
          // ignore
        }
      });
    return () => {
      cancelled = true;
    };
  }, [open, oauthAvailable]);

  const pollJob = useCallback(
    async (jobId: string, manual = false) => {
      if (manual) setPolling(true);
      try {
        const next = await api.getOAuthJob(jobId);
        setJob(next);
        if (next.state === 'complete' || next.state === 'succeeded') {
          try {
            sessionStorage.removeItem(JOB_STORAGE_KEY);
          } catch {
            // ignore
          }
          toast.success(zh ? 'OAuth 授权成功，账号已加入池中' : 'OAuth account imported');
          await onRefresh();
        } else if (!ACTIVE_STATES.has(next.state)) {
          try {
            sessionStorage.removeItem(JOB_STORAGE_KEY);
          } catch {
            // ignore
          }
        }
      } catch (err) {
        if (manual) {
          const msg = err instanceof ApiError ? err.code : String(err);
          toast.error(`${t('errorPrefix')}${msg}`);
        }
      } finally {
        if (manual) setPolling(false);
      }
    },
    [onRefresh, t, zh]
  );

  useEffect(() => {
    if (!open || !job || !ACTIVE_STATES.has(job.state)) return;
    const timer = window.setInterval(() => {
      void pollJob(job.id, false);
    }, 2000);
    return () => window.clearInterval(timer);
  }, [open, job, pollJob]);

  async function handleStartOAuth(e: FormEvent) {
    e.preventDefault();
    if (!validModels(models)) return;
    setBusy(true);
    try {
      const started = await api.startOAuth(
        {
          alias: alias.trim(),
          alias_email: aliasEmail.trim(),
          group,
          egress,
          proxy_url: egress === 'direct' ? '' : proxyUrl,
          models: parseModels(models),
        },
        csrf
      );
      setJob(started);
      setCode('');
      setProxyUrl('');
      try {
        sessionStorage.setItem(JOB_STORAGE_KEY, started.id);
      } catch {
        // ignore
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setBusy(false);
    }
  }

  async function handleSubmitCode(e: FormEvent) {
    e.preventDefault();
    if (!job || !code.trim()) return;
    setBusy(true);
    try {
      const next = await api.submitOAuthCode(job.id, code.trim(), csrf);
      setJob(next);
      setCode('');
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setBusy(false);
    }
  }

  async function handleCancelOAuth() {
    if (!job) return;
    setBusy(true);
    try {
      const next = await api.cancelOAuthJob(job.id, csrf);
      setJob(next);
      try {
        sessionStorage.removeItem(JOB_STORAGE_KEY);
      } catch {
        // ignore
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setBusy(false);
    }
  }

  async function handleManualCreate(e: FormEvent) {
    e.preventDefault();
    if (!validModels(mModels)) return;
    setMBusy(true);
    try {
      await api.createCredentialManual(
        {
          provider: 'agy',
          billing_group_id: mGroup,
          status: 'active',
          alias_name: mAlias.trim(),
          alias_email: mEmail.trim(),
          egress_mode: mEgress,
          max_concurrency: Math.max(1, Number(mConcurrency) || 1),
          priority: Number(mPriority) || 0,
          models: parseModels(mModels),
          secret: {
            access_token: mAccessToken.trim(),
            refresh_token: mRefreshToken.trim() || undefined,
            proxy_url: mEgress === 'direct' ? undefined : mProxy.trim() || undefined,
          },
        },
        csrf
      );
      toast.success(zh ? '账号凭证已导入' : 'Account credential imported');
      setMAlias('');
      setMEmail('');
      setMAccessToken('');
      setMRefreshToken('');
      setMProxy('');
      setMModels('');
      onOpenChange(false);
      await onRefresh();
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    } finally {
      setMBusy(false);
    }
  }

  async function copyUrl(url: string) {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(true);
      toast.success(zh ? '授权链接已复制' : 'Auth URL copied');
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error(zh ? '复制失败' : 'Copy failed');
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{zh ? '添加上游账号' : 'Add Upstream Account'}</DialogTitle>
          <DialogDescription>
            {zh
              ? '通过原生 OAuth 引导登录或手动录入 Token 将新账号接入共享调度池。'
              : 'Onboard a new upstream account via Native OAuth flow or manual token import.'}
          </DialogDescription>
        </DialogHeader>

        <Tabs defaultValue={oauthAvailable ? 'oauth' : 'manual'} className="space-y-4">
          <TabsList className="grid w-full grid-cols-2">
            <TabsTrigger value="oauth" className="gap-1.5">
              <Plug className="size-3.5" />
              {zh ? 'OAuth 授权导入' : 'Native OAuth'}
            </TabsTrigger>
            <TabsTrigger value="manual" className="gap-1.5">
              <KeyRound className="size-3.5" />
              {zh ? '手动 Token 导入' : 'Manual Token'}
            </TabsTrigger>
          </TabsList>

          {/* OAuth Tab */}
          <TabsContent value="oauth" className="space-y-4">
            {!oauthAvailable ? (
              <div className="rounded-lg border border-warning/30 bg-warning-bg/50 p-3.5 text-sm text-warning">
                {zh
                  ? '服务端未启用原生 OAuth 引导器（请检查 SUBSHARE_AGY 与密钥环配置），可使用右侧「手动 Token 导入」。'
                  : 'Native OAuth broker is unavailable on this server. Use Manual Token import instead.'}
              </div>
            ) : job ? (
              <div className="space-y-4 rounded-lg border border-border bg-muted/30 p-4">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <span className="text-sm font-medium">{zh ? '授权任务状态' : 'OAuth Job Status'}</span>
                    <Badge variant={jobBadgeVariant(job.state)}>{job.state}</Badge>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <Button
                      size="xs"
                      variant="outline"
                      disabled={polling}
                      onClick={() => void pollJob(job.id, true)}
                    >
                      <RefreshCw className={`size-3 ${polling ? 'animate-spin' : ''}`} />
                      {zh ? '刷新' : 'Refresh'}
                    </Button>
                    {ACTIVE_STATES.has(job.state) && (
                      <Button
                        size="xs"
                        variant="ghost"
                        disabled={busy}
                        onClick={() => void handleCancelOAuth()}
                        className="text-destructive hover:text-destructive"
                      >
                        <XCircle className="size-3" />
                        {zh ? '取消' : 'Cancel'}
                      </Button>
                    )}
                  </div>
                </div>

                {job.url && ACTIVE_STATES.has(job.state) && (
                  <div className="space-y-2">
                    <Label className="text-xs">{zh ? '第一步：打开授权链接完成登录' : 'Step 1: Open Authorization URL'}</Label>
                    <div className="flex items-center gap-2">
                      <Input readOnly value={job.url} className="h-8 font-mono text-xs" />
                      <Button size="icon-sm" variant="outline" onClick={() => void copyUrl(job.url)}>
                        {copied ? <Check className="size-3.5 text-success" /> : <Copy className="size-3.5" />}
                      </Button>
                      <Button size="sm" asChild className="h-8 shrink-0">
                        <a href={job.url} target="_blank" rel="noreferrer">
                          <ExternalLink className="size-3.5" />
                          {zh ? '打开' : 'Open'}
                        </a>
                      </Button>
                    </div>
                  </div>
                )}

                {job.state === 'awaiting_code' && (
                  <form onSubmit={handleSubmitCode} className="space-y-2 border-t border-border pt-3">
                    <Label htmlFor="oauth-code" className="text-xs">
                      {zh ? '第二步：粘贴回调 URL 或授权码' : 'Step 2: Paste callback URL or code'}
                    </Label>
                    <div className="flex gap-2">
                      <Input
                        id="oauth-code"
                        required
                        value={code}
                        onChange={(e) => setCode(e.target.value)}
                        placeholder="http://localhost:.../callback?code=... 或授权码"
                        className="h-9 font-mono text-xs"
                      />
                      <Button type="submit" disabled={busy || !code.trim()}>
                        {busy && <Loader2 className="size-4 animate-spin" />}
                        {zh ? '提交' : 'Submit'}
                      </Button>
                    </div>
                  </form>
                )}

                {!ACTIVE_STATES.has(job.state) && (
                  <div className="flex justify-end gap-2 pt-2">
                    <Button variant="outline" size="sm" onClick={() => setJob(null)}>
                      {zh ? '导入另一个账号' : 'Import Another'}
                    </Button>
                    <Button size="sm" onClick={() => onOpenChange(false)}>
                      {zh ? '完成' : 'Done'}
                    </Button>
                  </div>
                )}
              </div>
            ) : (
              <form onSubmit={handleStartOAuth} className="space-y-3.5">
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label>{zh ? '账号别名' : 'Alias Name'}</Label>
                    <Input
                      required
                      value={alias}
                      onChange={(e) => setAlias(e.target.value)}
                      placeholder="pro-acct-01"
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{zh ? '账号邮箱备注' : 'Alias Email'}</Label>
                    <Input
                      required
                      value={aliasEmail}
                      onChange={(e) => setAliasEmail(e.target.value)}
                      placeholder="user@example.com"
                    />
                  </div>
                </div>

                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label>{zh ? '计费分组' : 'Billing Group'}</Label>
                    <Select value={group} onValueChange={setGroup}>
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
                    <Label>{zh ? '网络出口模式' : 'Egress Mode'}</Label>
                    <Select value={egress} onValueChange={setEgress}>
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
                </div>

                {egress !== 'direct' && (
                  <div className="space-y-1.5">
                    <Label>{zh ? '代理地址 (Proxy URL)' : 'Proxy URL'}</Label>
                    <Input
                      required
                      value={proxyUrl}
                      onChange={(e) => setProxyUrl(e.target.value)}
                      placeholder="http://user:pass@127.0.0.1:7890"
                      className="font-mono text-xs"
                    />
                  </div>
                )}

                <ModelWhitelistEditor value={models} onChange={setModels} creating />

                <DialogFooter>
                  <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
                    {zh ? '取消' : 'Cancel'}
                  </Button>
                  <Button type="submit" disabled={busy || !validModels(models)}>
                    {busy && <Loader2 className="size-4 animate-spin" />}
                    {zh ? '生成 OAuth 授权链接' : 'Start OAuth Login'}
                  </Button>
                </DialogFooter>
              </form>
            )}
          </TabsContent>

          {/* Manual Token Import Tab */}
          <TabsContent value="manual">
            <form onSubmit={handleManualCreate} className="space-y-3.5">
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{zh ? '账号别名' : 'Alias Name'}</Label>
                  <Input required value={mAlias} onChange={(e) => setMAlias(e.target.value)} placeholder="manual-01" />
                </div>
                <div className="space-y-1.5">
                  <Label>{zh ? '账号邮箱备注' : 'Alias Email'}</Label>
                  <Input required value={mEmail} onChange={(e) => setMEmail(e.target.value)} placeholder="user@example.com" />
                </div>
              </div>

              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{zh ? '计费分组' : 'Billing Group'}</Label>
                  <Select value={mGroup} onValueChange={setMGroup}>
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
                  <Label>{zh ? '出口模式' : 'Egress Mode'}</Label>
                  <Select value={mEgress} onValueChange={setMEgress}>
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
              </div>

              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{zh ? '最大并发 (Max Concurrency)' : 'Max Concurrency'}</Label>
                  <Input
                    type="number"
                    min={1}
                    max={1000}
                    required
                    value={mConcurrency}
                    onChange={(e) => setMConcurrency(e.target.value)}
                  />
                </div>
                <div className="space-y-1.5">
                  <Label>{zh ? '调度优先级 (Priority)' : 'Priority'}</Label>
                  <Input
                    type="number"
                    value={mPriority}
                    onChange={(e) => setMPriority(e.target.value)}
                  />
                </div>
              </div>

              {mEgress !== 'direct' && (
                <div className="space-y-1.5">
                  <Label>{zh ? '代理地址' : 'Proxy URL'}</Label>
                  <Input
                    required
                    value={mProxy}
                    onChange={(e) => setMProxy(e.target.value)}
                    placeholder="socks5://127.0.0.1:1080"
                    className="font-mono text-xs"
                  />
                </div>
              )}

              <div className="space-y-1.5">
                <Label>Access Token</Label>
                <Input
                  required
                  type="password"
                  value={mAccessToken}
                  onChange={(e) => setMAccessToken(e.target.value)}
                  placeholder="ya29...."
                  className="font-mono text-xs"
                />
              </div>

              <div className="space-y-1.5">
                <Label>Refresh Token ({zh ? '可选' : 'Optional'})</Label>
                <Input
                  type="password"
                  value={mRefreshToken}
                  onChange={(e) => setMRefreshToken(e.target.value)}
                  placeholder="1//..."
                  className="font-mono text-xs"
                />
              </div>

              <ModelWhitelistEditor value={mModels} onChange={setMModels} creating />

              <DialogFooter>
                <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
                  {zh ? '取消' : 'Cancel'}
                </Button>
                <Button type="submit" disabled={mBusy || !validModels(mModels)}>
                  {mBusy && <Loader2 className="size-4 animate-spin" />}
                  {zh ? '导入账号' : 'Import Account'}
                </Button>
              </DialogFooter>
            </form>
          </TabsContent>
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}
