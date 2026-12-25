const count = (n, one, many) => `${n} ${n === 1 ? one : many}`

// One line on what is lying around in a project's main folder, or '' if
// nothing is. status is what getTidyPlan returns.
export function tidySummary(status) {
  const plan = status?.plan
  if (!plan) return ''
  const parts = []
  if (plan.branch !== plan.default_branch) parts.push(plan.branch ? `is on ${plan.branch}` : 'is on a detached commit')
  if (plan.save.length) parts.push(`has ${count(plan.save.length, 'leftover file', 'leftover files')}`)
  if (plan.unpushed) parts.push(`has ${count(plan.unpushed, 'unpushed commit', 'unpushed commits')}`)
  if (parts.length) return `The main folder ${parts.join(', ')}.`
  const ignorable = plan.kept.filter(k => k.ignore).length
  return ignorable ? `The main folder has ${count(ignorable, 'local config file', 'local config files')} git does not ignore.` : ''
}
