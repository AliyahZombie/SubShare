import type { ComponentType, ReactNode } from "react"
import { useQuery } from "@tanstack/react-query"
import { ChevronDown } from "lucide-react"
import { Service } from "@/bridge"
import { useT } from "@/i18n"
import { usePrefs, useSetPrefs } from "@/lib/queries"
import { Empty, Failure, Wait } from "./shared"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu"

export type ApplicationProps = { id: string; name: string; heading: ReactNode }

// Remount app-specific mutations on selection, leaving account queries and
// navigation intact. The desktop service exposes graphical capabilities only.
export function ApplicationView({ view: View }: { view: ComponentType<ApplicationProps> }) {
  const t = useT()
  const apps = useQuery({
    queryKey: ["applications"],
    queryFn: () => Service.Applications(),
    staleTime: Infinity,
  })
  const prefs = usePrefs()
  const save = useSetPrefs()
  if (apps.isPending || prefs.isPending) return <Wait />
  if (apps.error) return <Failure error={apps.error} retry={apps.refetch} />
  if (prefs.error) return <Failure error={prefs.error} retry={prefs.refetch} />
  const items = apps.data ?? []
  const current = items.find((app) => app.id === prefs.data.app_id) ?? items[0]
  if (!current) return <Empty title={t("暂无可用的图形应用")} />

  const heading = (
    <h2 aria-label={current.name} className="min-w-0 truncate">
      {items.length === 1 ? (
        current.name
      ) : (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label={t("切换应用")}
              disabled={save.isPending}
              className="flex max-w-full cursor-pointer items-center gap-2 rounded-sm focus-visible:outline-2 disabled:opacity-60"
            >
              <span className="truncate">{current.name}</span>
              <ChevronDown className="size-[0.62em] min-w-4 shrink-0 opacity-70" />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="min-w-48">
            <DropdownMenuRadioGroup
              value={current.id}
              onValueChange={(app_id) => {
                if (app_id !== current.id) save.mutate({ app_id })
              }}
            >
              {items.map((app) => (
                <DropdownMenuRadioItem key={app.id} value={app.id}>
                  {app.name}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </h2>
  )
  return <View key={current.id} id={current.id} name={current.name} heading={heading} />
}
