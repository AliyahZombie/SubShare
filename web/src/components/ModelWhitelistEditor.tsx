import { useEffect, useState } from 'react';
import { Eraser, Plus } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { api } from '../api';
import { useI18n } from '../i18n';

export function parseModels(value: string): string[] {
  return value.split(/[,\s]+/).filter(Boolean);
}

export function validModelName(name: string): boolean {
  return /^[A-Za-z0-9._@:/-]{1,256}$/.test(name);
}

export function validModelRule(rule: string): boolean {
  return rule.length <= 256 && validModelName(rule.endsWith('*') ? rule.slice(0, -1) : rule);
}

export function validModels(value: string): boolean {
  const models = parseModels(value);
  return models.length <= 100 && models.every(validModelRule);
}

export function ModelWhitelistEditor({
  value,
  onChange,
  disabled = false,
  creating = false,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
  creating?: boolean;
}) {
  const { t } = useI18n();
  const [suggestions, setSuggestions] = useState<string[]>([]);
  const [unavailable, setUnavailable] = useState(false);

  useEffect(() => {
    let cancelled = false;
    api
      .getModels()
      .then((res) => {
        if (!cancelled) {
          setSuggestions([...new Set(res.models.map((m) => m.mapping.native))].sort());
        }
      })
      .catch(() => {
        if (!cancelled) setUnavailable(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const invalid = !validModels(value);
  const models = parseModels(value);
  const availableSuggestions = suggestions.filter((m) => !models.includes(m));

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <Label>{t('modelsLabel')}</Label>
        <span className="text-xs text-muted-foreground">{models.length}/100</span>
      </div>
      <Textarea
        rows={4}
        spellCheck={false}
        disabled={disabled}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={invalid}
        className="font-mono text-xs"
        placeholder="gemini-3-pro-high&#10;claude-*"
      />
      <p className="text-xs text-muted-foreground">
        {t(creating ? 'modelsCreateHint' : 'modelsHint')} {t('modelRuleHint')}
      </p>
      {invalid && (
        <p role="alert" className="text-xs font-medium text-destructive">
          {t('modelsInvalid')}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Select
          value=""
          disabled={disabled || availableSuggestions.length === 0}
          onValueChange={(model) => {
            if (!disabled && model && availableSuggestions.includes(model)) {
              onChange([...models, model].join('\n'));
            }
          }}
        >
          <SelectTrigger className="h-8 w-56 text-xs">
            <Plus className="size-3.5 text-muted-foreground" />
            <SelectValue placeholder={t('modelsSuggestions')} />
          </SelectTrigger>
          <SelectContent>
            {availableSuggestions.map((model) => (
              <SelectItem key={model} value={model} className="font-mono text-xs">
                {model}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={disabled || !value}
          onClick={() => onChange('')}
          className="h-8 text-xs"
        >
          <Eraser className="size-3.5" />
          {t('modelsClear')}
        </Button>
      </div>
      {unavailable && <p className="text-xs text-muted-foreground">{t('modelsUnavailable')}</p>}
    </div>
  );
}
