// Some Pi registries omit the version from Claude display names. Only enrich
// generic family names using an explicit version in that same model's ID.
export function modelDisplayName(model) {
  const name=model?.name || model?.id || ''
  const family=/^(?:claude\s+)?(sonnet|opus|haiku)$/i.exec(name)?.[1]?.toLowerCase()
  if(!family || typeof model?.id!=='string') return name
  // A dated ID's eight-digit suffix is a build date, never a minor version.
  const modern=/(?:^|[./])claude-(sonnet|opus|haiku)-(\d{1,2})(?:[-.](\d{1,2})(?!\d))?(?=$|[-.:/@])/i.exec(model.id)
  const legacy=/(?:^|[./])claude-(\d{1,2})(?:[-.](\d{1,2})(?!\d))?-(sonnet|opus|haiku)(?=$|[-.:/@])/i.exec(model.id)
  const match=modern?.[1]?.toLowerCase()===family ? [modern[2],modern[3]] : legacy?.[3]?.toLowerCase()===family ? [legacy[1],legacy[2]] : null
  return match ? `Claude ${family[0].toUpperCase()+family.slice(1)} ${match.filter(Boolean).join('.')}` : name
}
