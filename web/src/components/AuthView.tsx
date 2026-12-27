import { useState, type FormEvent } from 'react';
import { Globe, Loader2, Lock, Monitor, Moon, Sun, User } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { api, ApiError } from '../api';
import { useI18n } from '../i18n';
import { useTheme, type ThemeMode } from '../theme';

interface AuthViewProps {
  registrationEnabled: boolean;
  onAuthenticated: () => Promise<void>;
}

export function AuthView({ registrationEnabled, onAuthenticated }: AuthViewProps) {
  const { t, locale, setLocale } = useI18n();
  const { mode, setMode } = useTheme();
  const [tab, setTab] = useState<'login' | 'register'>('login');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setErrorMsg(null);
    setBusy(true);
    try {
      if (tab === 'login') {
        await api.login(username.trim(), password);
        toast.success(locale === 'zh' ? '登录成功' : 'Signed in');
        await onAuthenticated();
      } else {
        await api.register(username.trim(), password);
        toast.success(t('registerSuccess'));
        setPassword('');
        setTab('login');
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.code : String(err);
      setErrorMsg(`${t('errorPrefix')}${msg}`);
    } finally {
      setBusy(false);
    }
  }

  function cycleTheme() {
    const order: ThemeMode[] = ['light', 'dark', 'system'];
    setMode(order[(order.indexOf(mode) + 1) % order.length]);
  }

  return (
    <div className="relative flex min-h-screen flex-col items-center justify-center bg-background px-4 py-10">
      {/* Top-right controls */}
      <div className="absolute top-4 right-4 flex items-center gap-1.5">
        <Button
          variant="outline"
          size="sm"
          onClick={() => setLocale(locale === 'zh' ? 'en' : 'zh')}
          className="h-8 gap-1.5 text-xs"
        >
          <Globe className="size-3.5" />
          {locale === 'zh' ? 'EN' : '中文'}
        </Button>
        <Button variant="outline" size="icon-sm" onClick={cycleTheme} title={t('themeMode')}>
          {mode === 'light' ? (
            <Sun className="size-4" />
          ) : mode === 'dark' ? (
            <Moon className="size-4" />
          ) : (
            <Monitor className="size-4" />
          )}
        </Button>
      </div>

      <div className="w-full max-w-md space-y-6">
        <div className="flex flex-col items-center text-center">
          <div className="mb-3 flex size-12 items-center justify-center rounded-2xl bg-primary text-lg font-bold text-primary-foreground shadow-sm">
            S
          </div>
          <h1 className="text-2xl font-semibold tracking-tight">SubShare</h1>
          <p className="mt-1 text-sm text-muted-foreground">{t('brandTagline')}</p>
        </div>

        <Card className="shadow-sm">
          <CardHeader className="pb-4">
            {registrationEnabled ? (
              <Tabs
                value={tab}
                onValueChange={(v) => {
                  setTab(v as 'login' | 'register');
                  setErrorMsg(null);
                }}
              >
                <TabsList className="grid w-full grid-cols-2">
                  <TabsTrigger value="login">{t('login')}</TabsTrigger>
                  <TabsTrigger value="register">{t('register')}</TabsTrigger>
                </TabsList>
              </Tabs>
            ) : (
              <div>
                <CardTitle className="text-lg">{t('login')}</CardTitle>
                <CardDescription className="mt-1">{t('registrationDisabled')}</CardDescription>
              </div>
            )}
          </CardHeader>

          <CardContent>
            <form onSubmit={handleSubmit} className="space-y-4">
              {errorMsg && (
                <div className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                  {errorMsg}
                </div>
              )}

              <div className="space-y-2">
                <Label htmlFor="auth-username">{t('username')}</Label>
                <div className="relative">
                  <User className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    id="auth-username"
                    required
                    autoComplete="username"
                    placeholder={t('usernamePlaceholder')}
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    className="pl-9"
                  />
                </div>
              </div>

              <div className="space-y-2">
                <Label htmlFor="auth-password">{t('password')}</Label>
                <div className="relative">
                  <Lock className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    id="auth-password"
                    type="password"
                    required
                    autoComplete={tab === 'login' ? 'current-password' : 'new-password'}
                    placeholder={t('passwordPlaceholder')}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    className="pl-9"
                  />
                </div>
              </div>

              <Button type="submit" disabled={busy} className="w-full">
                {busy && <Loader2 className="size-4 animate-spin" />}
                {tab === 'login' ? t('loginSubmit') : t('registerSubmit')}
              </Button>
            </form>
          </CardContent>
        </Card>

        <p className="text-center text-xs text-muted-foreground">{t('brandNotice')}</p>
      </div>
    </div>
  );
}
