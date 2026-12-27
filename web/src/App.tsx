import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react';
import {
  Activity,
  ChevronLeft,
  ChevronRight,
  Gauge,
  Globe,
  KeyRound,
  Layers,
  LayoutDashboard,
  Loader2,
  LogOut,
  Menu,
  Monitor,
  Moon,
  RefreshCw,
  Server,
  ShieldCheck,
  Sun,
  Tags,
  Users,
  Wallet,
} from 'lucide-react';
import { toast } from 'sonner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Separator } from '@/components/ui/separator';
import { Sheet, SheetContent } from '@/components/ui/sheet';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';
import { api, ApiError, type ConsoleState } from './api';
import { AuthView } from './components/AuthView';
import { useI18n } from './i18n';
import { useTheme } from './theme';
import { OverviewPanel } from './panels/OverviewPanel';

const LedgerPanel = lazy(() =>
  import('./panels/LedgerPanel').then((m) => ({ default: m.LedgerPanel }))
);
const RequestsPanel = lazy(() =>
  import('./panels/RequestsPanel').then((m) => ({ default: m.RequestsPanel }))
);
const ApiKeysPanel = lazy(() =>
  import('./panels/ApiKeysPanel').then((m) => ({ default: m.ApiKeysPanel }))
);
const UsersPanel = lazy(() =>
  import('./panels/UsersPanel').then((m) => ({ default: m.UsersPanel }))
);
const GroupsPanel = lazy(() =>
  import('./panels/GroupsPanel').then((m) => ({ default: m.GroupsPanel }))
);
const ModelPricingPanel = lazy(() =>
  import('./panels/ModelPricingPanel').then((m) => ({ default: m.ModelPricingPanel }))
);
const QuotaGroupsPanel = lazy(() =>
  import('./panels/QuotaGroupsPanel').then((m) => ({ default: m.QuotaGroupsPanel }))
);
const CredentialsPanel = lazy(() =>
  import('./panels/CredentialsPanel').then((m) => ({ default: m.CredentialsPanel }))
);
const AuditPanel = lazy(() =>
  import('./panels/AuditPanel').then((m) => ({ default: m.AuditPanel }))
);

export type NavTabId =
  | 'overview'
  | 'keys'
  | 'requests'
  | 'ledger'
  | 'credentials'
  | 'users'
  | 'groups'
  | 'modelPricing'
  | 'quotaGroups'
  | 'audit';

interface NavItem {
  id: NavTabId;
  labelZh: string;
  labelEn: string;
  icon: React.ComponentType<{ className?: string }>;
  section: 'console' | 'admin';
  rootOnly?: boolean;
}

const NAV_ITEMS: NavItem[] = [
  { id: 'overview', labelZh: '数据看板', labelEn: 'Dashboard', icon: LayoutDashboard, section: 'console' },
  { id: 'keys', labelZh: '令牌管理', labelEn: 'API Tokens', icon: KeyRound, section: 'console' },
  { id: 'requests', labelZh: '使用日志', labelEn: 'Usage Logs', icon: Activity, section: 'console' },
  { id: 'ledger', labelZh: '钱包账单', labelEn: 'Wallet & Ledger', icon: Wallet, section: 'console' },
  { id: 'credentials', labelZh: '账号管理', labelEn: 'Accounts', icon: Server, section: 'admin', rootOnly: true },
  { id: 'users', labelZh: '用户管理', labelEn: 'Users', icon: Users, section: 'admin', rootOnly: true },
  { id: 'groups', labelZh: '计费分组', labelEn: 'Billing Groups', icon: Layers, section: 'admin', rootOnly: true },
  { id: 'modelPricing', labelZh: '模型定价', labelEn: 'Models & Pricing', icon: Tags, section: 'admin', rootOnly: true },
  { id: 'quotaGroups', labelZh: '配额分组', labelEn: 'Quota Groups', icon: Gauge, section: 'admin', rootOnly: true },
  { id: 'audit', labelZh: '审计日志', labelEn: 'Audit Logs', icon: ShieldCheck, section: 'admin', rootOnly: true },
];

function readHashTab(): NavTabId {
  if (typeof window === 'undefined') return 'overview';
  const raw = window.location.hash.replace(/^#\/?/, '') as NavTabId;
  return NAV_ITEMS.some((n) => n.id === raw) ? raw : 'overview';
}

export function App() {
  const { t, locale, setLocale } = useI18n();
  const { mode, setMode } = useTheme();
  const [state, setState] = useState<ConsoleState | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [activeTab, setActiveTabState] = useState<NavTabId>(readHashTab);
  const [quotaCredential, setQuotaCredential] = useState('');
  const [apiKeysUserFilter, setApiKeysUserFilter] = useState<string>('');
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  const navigate = useCallback((tab: string) => {
    const next = (NAV_ITEMS.some((n) => n.id === tab) ? tab : 'overview') as NavTabId;
    setActiveTabState(next);
    setMobileMenuOpen(false);
    if (typeof window !== 'undefined' && window.location.hash !== `#/${next}`) {
      window.history.replaceState(null, '', `#/${next}`);
    }
  }, []);

  useEffect(() => {
    const onHashChange = () => setActiveTabState(readHashTab());
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

  const loadState = useCallback(
    async (silent = false) => {
      if (silent) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      try {
        const next = await api.getState();
        setState(next);
      } catch (err) {
        const msg = err instanceof ApiError ? err.code : String(err);
        toast.error(`${t('errorPrefix')}${msg}`);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [t]
  );

  useEffect(() => {
    void loadState(false);
  }, [loadState]);

  const isRoot = state?.user?.role === 'root';
  const visibleItems = useMemo(
    () => NAV_ITEMS.filter((item) => !item.rootOnly || isRoot),
    [isRoot]
  );

  useEffect(() => {
    if (!visibleItems.some((item) => item.id === activeTab)) {
      navigate('overview');
    }
  }, [visibleItems, activeTab, navigate]);

  const activeNavItem = visibleItems.find((i) => i.id === activeTab) ?? visibleItems[0];

  async function handleLogout() {
    try {
      await api.logout(state?.csrf);
      toast.success(locale === 'zh' ? '已退出登录' : 'Signed out');
      navigate('overview');
      await loadState(false);
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      toast.error(`${t('errorPrefix')}${msg}`);
    }
  }

  if (loading && !state) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-background">
        <div className="flex items-center gap-2.5 text-sm text-muted-foreground">
          <Loader2 className="size-4 animate-spin text-primary" />
          <span>{t('loading')}</span>
        </div>
      </div>
    );
  }

  if (!state?.authenticated || !state.user) {
    return (
      <AuthView
        registrationEnabled={Boolean(state?.registration)}
        onAuthenticated={async () => {
          await loadState(false);
        }}
      />
    );
  }

  const csrf = state.csrf || '';
  const consoleNav = visibleItems.filter((i) => i.section === 'console');
  const adminNav = visibleItems.filter((i) => i.section === 'admin');

  const renderNavContent = (collapsed: boolean) => (
    <div className="flex h-full flex-col">
      {/* Brand header */}
      <div
        className={cn(
          'flex h-14 items-center border-b border-border px-3',
          collapsed ? 'justify-center' : 'justify-between'
        )}
      >
        <div className="flex items-center gap-2.5 overflow-hidden">
          <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary text-sm font-bold text-primary-foreground shadow-xs">
            S
          </div>
          {!collapsed && (
            <div className="flex flex-col leading-tight">
              <span className="text-sm font-semibold tracking-tight">SubShare</span>
              <span className="text-[11px] text-muted-foreground">
                {locale === 'zh' ? '管理控制台' : 'Admin Console'}
              </span>
            </div>
          )}
        </div>
      </div>

      {/* Nav sections */}
      <nav className="flex-1 space-y-5 overflow-y-auto px-2.5 py-4">
        <div className="space-y-1">
          {!collapsed && (
            <div className="px-2.5 pb-1 text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
              {locale === 'zh' ? '控制台' : 'Console'}
            </div>
          )}
          {consoleNav.map((item) => {
            const Icon = item.icon;
            const label = locale === 'zh' ? item.labelZh : item.labelEn;
            const active = activeTab === item.id;
            const btn = (
              <button
                key={item.id}
                type="button"
                onClick={() => navigate(item.id)}
                className={cn(
                  'flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm font-medium transition-colors',
                  collapsed && 'justify-center px-0',
                  active
                    ? 'bg-[var(--active)] text-[var(--active-fg)]'
                    : 'text-[var(--nav)] hover:bg-accent hover:text-foreground'
                )}
              >
                <Icon className="size-4 shrink-0" />
                {!collapsed && <span className="truncate">{label}</span>}
              </button>
            );
            return collapsed ? (
              <Tooltip key={item.id}>
                <TooltipTrigger asChild>{btn}</TooltipTrigger>
                <TooltipContent side="right">{label}</TooltipContent>
              </Tooltip>
            ) : (
              btn
            );
          })}
        </div>

        {adminNav.length > 0 && (
          <div className="space-y-1">
            {collapsed ? (
              <Separator className="my-2" />
            ) : (
              <div className="px-2.5 pb-1 text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
                {locale === 'zh' ? '平台管理' : 'Management'}
              </div>
            )}
            {adminNav.map((item) => {
              const Icon = item.icon;
              const label = locale === 'zh' ? item.labelZh : item.labelEn;
              const active = activeTab === item.id;
              const btn = (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => navigate(item.id)}
                  className={cn(
                    'flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm font-medium transition-colors',
                    collapsed && 'justify-center px-0',
                    active
                      ? 'bg-[var(--active)] text-[var(--active-fg)]'
                      : 'text-[var(--nav)] hover:bg-accent hover:text-foreground'
                  )}
                >
                  <Icon className="size-4 shrink-0" />
                  {!collapsed && <span className="truncate">{label}</span>}
                </button>
              );
              return collapsed ? (
                <Tooltip key={item.id}>
                  <TooltipTrigger asChild>{btn}</TooltipTrigger>
                  <TooltipContent side="right">{label}</TooltipContent>
                </Tooltip>
              ) : (
                btn
              );
            })}
          </div>
        )}
      </nav>

      {/* Sidebar footer: collapse toggle on desktop */}
      <div className="hidden border-t border-border p-2.5 lg:block">
        <Button
          variant="ghost"
          size="sm"
          onClick={() => setSidebarCollapsed((v) => !v)}
          className={cn('w-full text-muted-foreground', collapsed ? 'justify-center px-0' : 'justify-between')}
        >
          {!collapsed && (
            <span className="text-xs">{locale === 'zh' ? '收起侧栏' : 'Collapse'}</span>
          )}
          {collapsed ? <ChevronRight className="size-4" /> : <ChevronLeft className="size-4" />}
        </Button>
      </div>
    </div>
  );

  return (
    <div className="flex min-h-screen bg-background text-foreground">
      {/* Desktop Left Sidebar */}
      <aside
        className={cn(
          'sticky top-0 hidden h-screen shrink-0 border-r border-border bg-sidebar transition-[width] duration-200 lg:block',
          sidebarCollapsed ? 'w-16' : 'w-56'
        )}
      >
        {renderNavContent(sidebarCollapsed)}
      </aside>

      {/* Mobile Drawer Sidebar */}
      <Sheet open={mobileMenuOpen} onOpenChange={setMobileMenuOpen}>
        <SheetContent side="left" className="w-64 p-0">
          {renderNavContent(false)}
        </SheetContent>
      </Sheet>

      {/* Main Column */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top Header */}
        <header className="sticky top-0 z-30 flex h-14 items-center justify-between gap-3 border-b border-border bg-card/90 px-4 backdrop-blur-md sm:px-6">
          <div className="flex min-w-0 items-center gap-2.5">
            <Button
              variant="ghost"
              size="icon-sm"
              className="lg:hidden"
              onClick={() => setMobileMenuOpen(true)}
              aria-label="Open menu"
            >
              <Menu className="size-5" />
            </Button>
            <h1 className="truncate text-base font-semibold tracking-tight">
              {locale === 'zh' ? activeNavItem.labelZh : activeNavItem.labelEn}
            </h1>
          </div>

          <div className="flex items-center gap-1.5">
            <Button
              variant="ghost"
              size="sm"
              disabled={refreshing}
              onClick={() => void loadState(true)}
              className="h-8 gap-1.5 text-xs text-muted-foreground hover:text-foreground"
            >
              <RefreshCw className={cn('size-3.5', refreshing && 'animate-spin')} />
              <span className="hidden sm:inline">{t('refresh')}</span>
            </Button>

            <Button
              variant="ghost"
              size="sm"
              onClick={() => setLocale(locale === 'zh' ? 'en' : 'zh')}
              className="h-8 gap-1.5 text-xs text-muted-foreground hover:text-foreground"
            >
              <Globe className="size-3.5" />
              <span>{locale === 'zh' ? 'EN' : '中文'}</span>
            </Button>

            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" title={t('themeMode')}>
                  {mode === 'light' ? (
                    <Sun className="size-4" />
                  ) : mode === 'dark' ? (
                    <Moon className="size-4" />
                  ) : (
                    <Monitor className="size-4" />
                  )}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuLabel>{t('themeMode')}</DropdownMenuLabel>
                <DropdownMenuSeparator />
                <DropdownMenuItem onClick={() => setMode('light')}>
                  <Sun className="size-4" />
                  {t('modeLight')}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => setMode('dark')}>
                  <Moon className="size-4" />
                  {t('modeDark')}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => setMode('system')}>
                  <Monitor className="size-4" />
                  {t('modeSystem')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>

            <Separator orientation="vertical" className="mx-1 h-5" />

            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="sm" className="h-8 gap-2 px-2">
                  <span className="flex size-6 items-center justify-center rounded-full bg-primary/15 text-xs font-semibold text-primary">
                    {state.user.username.slice(0, 1).toUpperCase()}
                  </span>
                  <span className="hidden max-w-28 truncate text-xs font-medium sm:inline">
                    {state.user.username}
                  </span>
                  <Badge variant={isRoot ? 'info' : 'secondary'} className="hidden text-[10px] md:inline-flex">
                    {isRoot ? 'Root' : 'User'}
                  </Badge>
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-48">
                <DropdownMenuLabel className="flex flex-col">
                  <span className="truncate text-sm font-medium">{state.user.username}</span>
                  <span className="text-xs font-normal text-muted-foreground">
                    {isRoot ? t('roleRoot') : t('roleUser')}
                  </span>
                </DropdownMenuLabel>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  onClick={() => void handleLogout()}
                  className="text-destructive focus:text-destructive"
                >
                  <LogOut className="size-4" />
                  {t('logout')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </header>

        {/* Main Content Area */}
        <main className="mx-auto w-full max-w-[1440px] flex-1 p-4 sm:p-6">
          <Suspense
            fallback={
              <div className="flex items-center justify-center gap-2 py-20 text-sm text-muted-foreground">
                <Loader2 className="size-4 animate-spin text-primary" />
                <span>{t('loading')}</span>
              </div>
            }
          >
            {activeTab === 'overview' && (
              <OverviewPanel state={state} onNavigate={navigate} />
            )}

            {activeTab === 'keys' && (
              <ApiKeysPanel
                isRoot={isRoot}
                users={state.users ?? []}
                currentUserId={state.user.id}
                initialUserId={apiKeysUserFilter || state.user.id}
                csrf={csrf}
              />
            )}

            {activeTab === 'requests' && (
              <RequestsPanel
                attempts={state.attempts ?? []}
                isRoot={isRoot}
                csrf={csrf}
                onRefresh={() => loadState(true)}
              />
            )}

            {activeTab === 'ledger' && (
              <LedgerPanel ledger={state.ledger ?? []} balance={state.balance} />
            )}

            {isRoot && activeTab === 'credentials' && (
              <CredentialsPanel
                credentials={state.credentials ?? []}
                groups={state.groups ?? []}
                samplerAvailable={Boolean(state.sampler_available)}
                oauthAvailable={Boolean(state.oauth_available)}
                csrf={csrf}
                onRefresh={() => loadState(true)}
                onManageQuota={(id) => {
                  setQuotaCredential(id);
                  navigate('quotaGroups');
                }}
              />
            )}

            {isRoot && activeTab === 'users' && (
              <UsersPanel
                users={state.users ?? []}
                csrf={csrf}
                onRefresh={() => loadState(true)}
                onViewKeys={(userId) => {
                  setApiKeysUserFilter(userId);
                  navigate('keys');
                }}
              />
            )}

            {isRoot && activeTab === 'groups' && (
              <GroupsPanel
                groups={state.groups ?? []}
                credentials={state.credentials ?? []}
                csrf={csrf}
                onRefresh={() => loadState(true)}
              />
            )}

            {isRoot && activeTab === 'modelPricing' && (
              <ModelPricingPanel csrf={csrf} />
            )}

            {isRoot && activeTab === 'quotaGroups' && (
              <QuotaGroupsPanel
                credentials={state.credentials ?? []}
                credentialId={quotaCredential}
                onCredentialChange={setQuotaCredential}
                csrf={csrf}
              />
            )}

            {isRoot && activeTab === 'audit' && (
              <AuditPanel initialAudit={state.audit ?? []} />
            )}
          </Suspense>
        </main>
      </div>
    </div>
  );
}

export default App;
