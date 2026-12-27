import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { Toaster } from 'sonner';
import { TooltipProvider } from '@/components/ui/tooltip';
import { App } from './App';
import { I18nProvider } from './i18n';
import { ThemeProvider, useTheme } from './theme';
import './index.css';

function ThemedToaster() {
  const { resolvedMode } = useTheme();
  return <Toaster theme={resolvedMode} position="top-right" richColors closeButton />;
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ThemeProvider>
      <I18nProvider>
        <TooltipProvider delayDuration={200}>
          <App />
          <ThemedToaster />
        </TooltipProvider>
      </I18nProvider>
    </ThemeProvider>
  </StrictMode>
);
