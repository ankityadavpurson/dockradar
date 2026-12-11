import ArrowUpCircleIcon from 'xedonium/icons/ArrowUpCircle'
import Badge from 'xedonium/Badge'
import Button from 'xedonium/Button'
import CloudUploadIcon from 'xedonium/icons/CloudUpload'
import Divider from 'xedonium/Divider'
import FileCode2Icon from 'xedonium/icons/FileCode2'
import Input from 'xedonium/Input'
import RefreshCwIcon from 'xedonium/icons/RefreshCw'
import SearchIcon from 'xedonium/icons/Search'
import Switch from 'xedonium/Switch'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import { BTN, ICON, INPUT, SEP } from './compact'

export default function Toolbar({
  isBusy, busyLabel = 'Working…', selectedCount, outdatedCount, visibleCount, totalCount,
  search, onSearch, filterOutdated, onFilterOutdated,  showFirstRunHint,
  hostFilter = '',
  onScan, onUpdateSelected, onUpdateAll, onSelectAll, onClearSelection, onOpenCompose,
}) {
  const filtering = !!search.trim() || filterOutdated || !!hostFilter

  const runText = showFirstRunHint ? 'Run first scan' : 'Scan'

  return (
    <Flex align="center" wrap gap={1} className="px-1 py-1 mb-2">

      <Button onClick={onScan} disabled={isBusy} className={`${BTN} mr-1`}>
        <RefreshCwIcon className={`${ICON} ${isBusy ? 'animate-spin' : ''}`} />
        {isBusy ? busyLabel : runText}
      </Button>

      <Divider orientation="vertical" className={SEP} />

      <Button variant="flat" onClick={onUpdateSelected}
        disabled={isBusy || selectedCount === 0} className={BTN}>
        <ArrowUpCircleIcon className={ICON} />
        Update selected
        {selectedCount > 0 && <Badge badgeContent={selectedCount} />}
      </Button>

      <Button variant="flat" onClick={onUpdateAll}
        disabled={isBusy || outdatedCount === 0} className={BTN}>
        <CloudUploadIcon className={ICON} />
        Update all
        {outdatedCount > 0 && <Badge badgeContent={outdatedCount} color="warning" />}
      </Button>

      <Divider orientation="vertical" className={SEP} />

      <Button variant="flat" onClick={onOpenCompose} tooltip="Compose stacks: link containers to their compose files"
        className={BTN}>
        <FileCode2Icon className={ICON} />
        Compose
      </Button>

      <Flex className="hidden flex-1 sm:flex" />

      <Stack gap={0} className="relative w-full transition-[width] sm:w-44 sm:focus-within:w-60">
        <Input
          type="search"
          placeholder="Search containers"
          aria-label="Search containers"
          value={search}
          onChange={onSearch}
          startAdornment={<SearchIcon />}
          clearable
          clearLabel="Clear search"
          className={`${INPUT} [&::-webkit-search-cancel-button]:hidden`}
        />
      </Stack>

      {filtering && (
        <span className="text-xs text-app-muted whitespace-nowrap tabular-nums px-1"
          title="Matching / total containers">
          {visibleCount} of {totalCount}
        </span>
      )}

      <Divider orientation="vertical" className={SEP} />

      <Switch label="Outdated only" checked={filterOutdated} onChange={onFilterOutdated}
        className="!min-h-0 !gap-1.5 px-1 !text-xs" />

      <Divider orientation="vertical" className={SEP} />

      <Button variant="flat" className={BTN} onClick={onSelectAll} tooltip="Select all visible containers">
        Select all
      </Button>
      {selectedCount > 0 && (
        <Button variant="flat" className={BTN} onClick={onClearSelection} tooltip={`Clear selection (${selectedCount})`}>
          Clear
        </Button>
      )}
    </Flex>
  )
}
