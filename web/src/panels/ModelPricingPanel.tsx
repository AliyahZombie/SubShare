import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { ArrowRight, Loader2, Pencil, RefreshCw, RotateCcw, Search, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  api,
  ApiError,
  formatUtcTime,
  type ModelNameMapping,
  type ModelPriceView,
  type PricingCatalogStatus,
} from '../api';
import { validModelName, validModelRule } from '../components/ModelWhitelistEditor';
import { useI18n } from '../i18n';

interface Props {
  csrf: string;
}

const PRICE_BUCKETS = [
  'input',
  'output',
  'reasoning',
  'cache_read',
  'cache_write',
  'input_audio',
  'output_audio',
] as const;

export function ModelPricingPanel({ csrf }: Props) {
  const { t, locale } = useI18n();
  const zh = locale === 'zh';

  // Pricing catalog status
  const [catalogStatus, setCatalogStatus] = useState<PricingCatalogStatus | null>(null);
  const [syncingCatalog, setSyncingCatalog] = useState(false);

  // Model directory & price inspector
  const [modelOptions, setModelOptions] = useState<string[]>([]);
  const [modelSearch, setModelSearch] = useState('');
  const [name, setName] = useState('');
  const [view, setView] = useState<ModelPriceView | null>(null);
  const [prices, setPrices] = useState<Record<string, string>>({});
  const [context, setContext] = useState('128000');
  const [output, setOutput] = useState('8192');
  const [busy, setBusy] = useState(false);

  // Name mappings
  const [source, setSource] = useState('');
  const [target, setTarget] = useState('');
  const [mappings, setMappings] = useState<ModelNameMapping[]>([]);
  const [targetView, setTargetView] = useState<ModelPriceView | null>(null);

  const from = source.trim();
  const to = target.trim();
  const validMapping =
    validModelRule(from) &&
    validModelName(to) &&
    !(from.endsWith('*') ? to.startsWith(from.slice(0, -1)) : from === to);

  const currentName = useRef('');
  const requestId = useRef(0);

  function notifyErr(e: unknown) {
    toast.error(t('errorPrefix') + (e instanceof ApiError ? e.code : String(e)));
  }

  function changeName(value: string) {
    currentName.current = value;
    requestId.current++;
    setName(value);
    setView(null);
  }

  async function lookup(value = name) {
    if (value !== currentName.current) return;
    const id = ++requestId.current;
    let v: ModelPriceView;
    try {
      v = await api.getModelPrice(value.trim());
    } catch (e) {
      if (id === requestId.current) notifyErr(e);
      return;
    }
    if (id !== requestId.current) return;
    setView(v);
    setPrices(v.custom?.prices ?? v.effective?.prices ?? {});
    setContext(String(v.custom?.context ?? v.effective?.context ?? 128000));
    setOutput(String(v.custom?.output ?? v.effective?.output ?? 8192));
  }

  async function refreshMappings() {
    const res = await api.getModelNameMappings();
    setMappings(res.mappings ?? []);
  }

  useEffect(() => {
    void refreshMappings().catch(notifyErr);
    void api
      .getModels()
      .then((x) => setModelOptions(Array.from(new Set(x.models.map((m) => m.mapping.native))).sort()))
      .catch(() => setModelOptions([]));
    void api
      .getPricingStatus()
      .then(setCatalogStatus)
      .catch(() => setCatalogStatus(null));
  }, []);

  useEffect(() => {
    setTargetView(null);
    if (!validModelName(to)) return;
    let active = true;
    const timer = setTimeout(() => {
      void api
        .getModelPrice(to)
        .then((v) => {
          if (active) setTargetView(v);
        })
        .catch(() => {
          if (active) setTargetView(null);
        });
    }, 250);
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [to]);

  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase();
    if (!q) return modelOptions;
    return modelOptions.filter((m) => m.toLowerCase().includes(q));
  }, [modelOptions, modelSearch]);

  async function handleSyncCatalog() {
    setSyncingCatalog(true);
    try {
      const next = await api.syncPricing(csrf);
      setCatalogStatus(next);
      toast.success(zh ? '官方价格目录同步完成' : 'Official pricing catalog synced');
      if (view) await lookup();
    } catch (e) {
      notifyErr(e);
    } finally {
      setSyncingCatalog(false);
    }
  }

  async function savePrice(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const p = Object.fromEntries(
        Object.entries(prices)
          .filter(([, v]) => v.trim())
          .map(([k, v]) => [k, v.trim()])
      );
      await api.saveModelPrice(
        { model_name: name.trim(), prices: p, context: Number(context), output: Number(output) },
        csrf
      );
      await lookup();
      toast.success(t('savePrice'));
    } catch (e) {
      notifyErr(e);
    } finally {
      setBusy(false);
    }
  }

  async function deletePrice() {
    if (!name.trim()) return;
    try {
      await api.deleteModelPrice(name.trim(), csrf);
      await lookup();
      toast.success(t('resetPrice'));
    } catch (e) {
      notifyErr(e);
    }
  }

  async function saveMapping(e: FormEvent) {
    e.preventDefault();
    if (!validMapping) return;
    try {
      await api.saveModelNameMapping({ source_model: from, target_model: to }, csrf);
      setSource('');
      toast.success(zh ? '模型映射已保存' : 'Model mapping saved');
      await refreshMappings();
      if (view) await lookup();
    } catch (e) {
      notifyErr(e);
    }
  }

  async function deleteMapping(v: string) {
    try {
      await api.deleteModelNameMapping(v, csrf);
      toast.success(zh ? '模型映射已删除' : 'Model mapping deleted');
      await refreshMappings();
      if (view) await lookup();
    } catch (e) {
      notifyErr(e);
    }
  }

  return (
    <div className="space-y-4">
      {/* Catalog status banner (New API sync style) */}
      <Card className="p-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2.5 text-sm">
            <span className="font-medium">{zh ? '官方价格目录：' : 'Pricing Catalog:'}</span>
            {catalogStatus ? (
              <>
                <Badge variant={catalogStatus.stale ? 'warning' : 'success'}>
                  {catalogStatus.stale ? (zh ? '已过期' : 'Stale') : zh ? '最新' : 'Fresh'}
                </Badge>
                <code className="text-xs text-muted-foreground">
                  {catalogStatus.source} · {catalogStatus.hash.slice(0, 10)}
                </code>
                <span className="text-xs text-muted-foreground">
                  {formatUtcTime(catalogStatus.fetched_at)}
                </span>
              </>
            ) : (
              <span className="text-xs text-muted-foreground">{zh ? '未加载目录状态' : 'Unavailable'}</span>
            )}
          </div>
          <Button variant="outline" size="sm" disabled={syncingCatalog} onClick={() => void handleSyncCatalog()}>
            <RefreshCw className={`size-3.5 ${syncingCatalog ? 'animate-spin' : ''}`} />
            {zh ? '同步官方价格' : 'Sync Catalog'}
          </Button>
        </div>
      </Card>

      <Tabs defaultValue="prices" className="space-y-4">
        <TabsList>
          <TabsTrigger value="prices">{zh ? '模型价格与覆盖' : 'Model Pricing & Overrides'}</TabsTrigger>
          <TabsTrigger value="mappings">
            {zh ? '模型重定向映射' : 'Model Name Mappings'} ({mappings.length})
          </TabsTrigger>
        </TabsList>

        <TabsContent value="prices" className="grid gap-4 lg:grid-cols-12">
          {/* Left: Model Directory */}
          <Card className="lg:col-span-4">
            <CardHeader className="pb-3">
              <CardTitle className="text-base">{zh ? '模型目录' : 'Model Directory'}</CardTitle>
              <CardDescription>
                {zh ? `共 ${modelOptions.length} 个已知模型，点击查看或覆写价格` : `${modelOptions.length} known models`}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="relative">
                <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={modelSearch}
                  onChange={(e) => setModelSearch(e.target.value)}
                  placeholder={zh ? '筛选模型...' : 'Filter models...'}
                  className="h-8 pl-9 text-xs"
                />
              </div>
              <div className="max-h-[420px] space-y-1 overflow-y-auto pr-1">
                {filteredModels.map((m) => (
                  <button
                    key={m}
                    type="button"
                    onClick={() => {
                      changeName(m);
                      void lookup(m);
                    }}
                    className={`flex w-full items-center justify-between rounded-md px-2.5 py-1.5 text-left font-mono text-xs transition-colors ${
                      name === m
                        ? 'bg-[var(--active)] font-medium text-[var(--active-fg)]'
                        : 'hover:bg-accent'
                    }`}
                  >
                    <span className="truncate">{m}</span>
                  </button>
                ))}
                {filteredModels.length === 0 && (
                  <p className="py-6 text-center text-xs text-muted-foreground">
                    {zh ? '无匹配模型' : 'No matching models'}
                  </p>
                )}
              </div>
            </CardContent>
          </Card>

          {/* Right: Price Inspector & Custom Override */}
          <Card className="lg:col-span-8">
            <CardHeader>
              <CardTitle className="text-base">{t('modelPricingTitle')}</CardTitle>
              <CardDescription>{t('modelPricingDesc')}</CardDescription>
            </CardHeader>
            <CardContent className="space-y-5">
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void lookup();
                }}
                className="flex flex-wrap items-end gap-2.5"
              >
                <div className="min-w-56 flex-1 space-y-1.5">
                  <Label htmlFor="price-model-name">{t('modelName')}</Label>
                  <Input
                    id="price-model-name"
                    required
                    value={name}
                    onChange={(e) => changeName(e.target.value)}
                    aria-invalid={Boolean(name) && !validModelName(name.trim())}
                    placeholder="gemini-3-pro-high"
                    className="font-mono text-sm"
                  />
                </div>
                <Button type="submit" variant="secondary" disabled={!validModelName(name.trim())}>
                  {t('loadPrice')}
                </Button>
              </form>

              {view && (
                <>
                  <div className="flex flex-wrap gap-2">
                    <Badge variant="outline">source: {view.source}</Badge>
                    {view.matched_rule && (
                      <Badge variant="info">
                        {t('matchedRule')} {view.matched_rule} → {view.mapped_to}
                      </Badge>
                    )}
                    {view.auto_matched_to && (
                      <Badge variant="secondary">
                        {t('automaticModelMatch')}: {view.auto_matched_to}
                      </Badge>
                    )}
                  </div>

                  <div className="grid gap-3 md:grid-cols-3">
                    {(
                      [
                        [t('originalPrice'), view.original_default?.prices, t('noDefaultPrice')],
                        [t('customPrice'), view.custom?.prices, zh ? '未设置覆盖' : 'No custom override'],
                        [t('effectivePrice'), view.effective?.prices, t('noEffectivePrice')],
                      ] as const
                    ).map(([label, values, empty]) => (
                      <div key={label} className="rounded-lg border border-border bg-muted/30 p-3">
                        <div className="mb-1.5 text-xs font-semibold">{label}</div>
                        {values ? (
                          <pre className="whitespace-pre-wrap font-mono text-[11px] text-muted-foreground">
                            {JSON.stringify(values, null, 2)}
                          </pre>
                        ) : (
                          <span className="text-xs text-muted-foreground">{empty}</span>
                        )}
                      </div>
                    ))}
                  </div>

                  <form onSubmit={savePrice} className="space-y-4 border-t border-border pt-4">
                    <div className="text-sm font-medium">
                      {zh ? '编辑自定义价格覆盖 (USD / 1M tokens)' : 'Edit Custom Price Override (USD / 1M tokens)'}
                    </div>
                    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                      {PRICE_BUCKETS.map((k) => (
                        <div key={k} className="space-y-1">
                          <Label className="font-mono text-xs">{k}</Label>
                          <Input
                            value={prices[k] ?? ''}
                            onChange={(e) => setPrices({ ...prices, [k]: e.target.value })}
                            inputMode="decimal"
                            placeholder="0.00"
                            className="h-8 font-mono text-xs"
                          />
                        </div>
                      ))}
                      <div className="space-y-1">
                        <Label className="text-xs">{t('modelContext')}</Label>
                        <Input
                          required
                          value={context}
                          onChange={(e) => setContext(e.target.value)}
                          inputMode="numeric"
                          className="h-8 font-mono text-xs"
                        />
                      </div>
                      <div className="space-y-1">
                        <Label className="text-xs">{t('modelOutput')}</Label>
                        <Input
                          required
                          value={output}
                          onChange={(e) => setOutput(e.target.value)}
                          inputMode="numeric"
                          className="h-8 font-mono text-xs"
                        />
                      </div>
                    </div>
                    <div className="flex flex-wrap gap-2">
                      <Button type="submit" disabled={busy}>
                        {busy && <Loader2 className="size-4 animate-spin" />}
                        {t('savePrice')}
                      </Button>
                      <Button type="button" variant="outline" onClick={() => void deletePrice()}>
                        <RotateCcw className="size-3.5" />
                        {t('resetPrice')}
                      </Button>
                    </div>
                  </form>
                </>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="mappings">
          <Card>
            <CardHeader>
              <CardTitle className="text-base">{t('mappingsTitle')}</CardTitle>
              <CardDescription>
                {t('modelRuleHint')} {t('mappingRules')}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <form onSubmit={saveMapping} className="grid gap-3 sm:grid-cols-3 sm:items-end">
                <div className="space-y-1.5">
                  <Label>{t('sourceModel')}</Label>
                  <Input
                    required
                    value={source}
                    onChange={(e) => setSource(e.target.value)}
                    aria-invalid={Boolean(source) && !validModelRule(from)}
                    placeholder="claude-3.5-sonnet-*"
                    className="font-mono text-xs"
                  />
                </div>
                <div className="space-y-1.5">
                  <Label>{t('targetModel')}</Label>
                  <Input
                    required
                    value={target}
                    onChange={(e) => setTarget(e.target.value)}
                    aria-invalid={Boolean(target) && !validModelName(to)}
                    placeholder="claude-sonnet-4-5"
                    className="font-mono text-xs"
                  />
                </div>
                <Button type="submit" disabled={!validMapping}>
                  {t('addMapping')}
                </Button>
              </form>

              {targetView && (
                <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs">
                  <span className="font-medium">{t('mappingPriceHint')}:</span>
                  <code className="font-mono">{target}</code>
                  <Badge variant={targetView.effective ? 'success' : 'destructive'}>
                    {targetView.source}
                  </Badge>
                  <span className="text-muted-foreground">
                    {targetView.effective
                      ? JSON.stringify(targetView.effective.prices)
                      : t('noEffectivePrice')}
                  </span>
                </div>
              )}

              <div className="rounded-lg border border-border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t('sourceModel')}</TableHead>
                      <TableHead className="w-8" />
                      <TableHead>{t('targetModel')}</TableHead>
                      <TableHead className="text-right">{zh ? '操作' : 'Actions'}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {mappings.length === 0 ? (
                      <TableRow>
                        <TableCell colSpan={4} className="py-8 text-center text-sm text-muted-foreground">
                          {zh ? '暂无模型名称映射' : 'No model mappings configured'}
                        </TableCell>
                      </TableRow>
                    ) : (
                      mappings.map((m) => (
                        <TableRow key={m.source_model}>
                          <TableCell className="font-mono text-xs">{m.source_model}</TableCell>
                          <TableCell>
                            <ArrowRight className="size-3.5 text-muted-foreground" />
                          </TableCell>
                          <TableCell className="font-mono text-xs">{m.target_model}</TableCell>
                          <TableCell className="text-right">
                            <div className="flex items-center justify-end gap-1">
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() => {
                                  setSource(m.source_model);
                                  setTarget(m.target_model);
                                }}
                                className="h-7 px-2 text-xs"
                              >
                                <Pencil className="size-3.5" />
                                {t('editMapping')}
                              </Button>
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() => void deleteMapping(m.source_model)}
                                className="h-7 px-2 text-xs text-destructive hover:text-destructive"
                              >
                                <Trash2 className="size-3.5" />
                                {t('deleteMapping')}
                              </Button>
                            </div>
                          </TableCell>
                        </TableRow>
                      ))
                    )}
                  </TableBody>
                </Table>
              </div>
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  );
}
