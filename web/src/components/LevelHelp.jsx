import { Popover } from 'antd'
import { QuestionCircleOutlined } from '@ant-design/icons'
import {
  LOG_LEVEL_LABEL, SEC_LEVEL_LABEL, LOG_LEVEL_DESC,
  LOG_LEVEL_HEX, SEC_LEVEL_HEX, logToSec
} from '../api'

// 等级只有一套：日志等级 Log-Level 0-7。安全等级不再单独判定，
// 规则打开「安全等级」开关后，档位直接按日志等级推导，右侧一列就是推导结果。
export function DualLevelTable({ logLevel }) {
  const lc = Number(logLevel)
  return (
    <div className="ll-lvt ll-lvt-withsec">
      <div className="ll-lvt-grp">日志等级 Log-Level（0-7）　右侧为推导出的安全等级</div>
      {LOG_LEVEL_LABEL.map((name, n) => {
        const s = logToSec(n)
        return (
          <div key={'l' + n} className={n === lc ? 'll-lvt-r on' : 'll-lvt-r'}>
            <span className="lv" style={{ background: LOG_LEVEL_HEX[n] }}>Log-Level {n}</span>
            <span className="nm">{name}</span>
            <span className="ds">{LOG_LEVEL_DESC[n]}</span>
            <span className="sc" style={{ color: SEC_LEVEL_HEX[s] }}>{SEC_LEVEL_LABEL[s]}</span>
          </div>
        )
      })}
      <div className="ll-lvt-f">
        安全等级由日志等级推导，没有第二套判定：L0-L2 是行为审计，L3-L7 依次是低危/中危/高危/紧急告警。
        规则库的「安全等级」开关只决定这条日志是否参与安全判定，关闭时详情不显示这一档。
      </div>
    </div>
  )
}

// 等级问号：规则库表单与日志详情用，当前档位高亮。
export function DualLevelHelp({ logLevel, size = 12, placement = 'bottomLeft' }) {
  return (
    <Popover placement={placement} trigger={['hover', 'click']} mouseEnterDelay={0.1}
      title="日志等级 Log-Level" content={<DualLevelTable logLevel={logLevel} />}
      overlayStyle={{ maxWidth: 640 }}>
      <QuestionCircleOutlined className="ll-help" style={{ fontSize: size }} />
    </Popover>
  )
}

// 规则库表单选了兜底日志等级时，提示该等级对应的安全等级档位。
export function logFallbackHint(v) {
  if (v === undefined || v === null || v === '' || Number(v) < 0) return '自动推导'
  const s = logToSec(v)
  return `安全等级将是 Sec-Level ${s} ${SEC_LEVEL_LABEL[s]}`
}
