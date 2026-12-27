import { Badge } from '@/components/ui/badge';
import { COMPACT_MODEL_PREVIEW_LIMIT, partitionCompactModels } from '../format';
import { useI18n } from '../i18n';

export { COMPACT_MODEL_PREVIEW_LIMIT, partitionCompactModels };

interface CompactModelListProps {
  models: string[];
}

export function CompactModelList({ models }: CompactModelListProps) {
  const { t } = useI18n();

  if (models.length === 0) {
    return <span className="text-xs text-warning">{t('modelsEmpty')}</span>;
  }

  const { preview, rest } = partitionCompactModels(models);

  return (
    <div className="flex max-w-xs flex-col gap-1.5">
      <div className="flex flex-wrap gap-1">
        {preview.map((model, i) => (
          <Badge
            key={`${model}-${i}`}
            variant={model.endsWith('*') ? 'info' : 'secondary'}
            className="break-all font-mono text-[11px] font-normal"
          >
            {model}
          </Badge>
        ))}
      </div>
      {rest.length > 0 && (
        <details className="group">
          <summary className="cursor-pointer select-none text-xs font-medium text-primary hover:underline">
            {t('modelsExpandPrefix')}
            {rest.length}
            {t('modelsExpandMiddle')}
            {models.length}
            {t('modelsExpandSuffix')}
          </summary>
          <div className="mt-1.5 flex max-h-48 flex-wrap gap-1 overflow-y-auto rounded-lg border border-border bg-muted/50 p-2">
            {rest.map((model, i) => (
              <Badge
                key={`${model}-${i + COMPACT_MODEL_PREVIEW_LIMIT}`}
                variant={model.endsWith('*') ? 'info' : 'secondary'}
                className="break-all font-mono text-[11px] font-normal"
              >
                {model}
              </Badge>
            ))}
          </div>
        </details>
      )}
    </div>
  );
}
