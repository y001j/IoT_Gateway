import type { ReactNode } from 'react';
import { Card, Collapse, Drawer, Space, Tag, Typography } from 'antd';

const { Paragraph, Text } = Typography;

interface RuleHelpProps {
  visible: boolean;
  onClose: () => void;
}

const temperatureCondition = {
  and: [
    { field: 'key', operator: 'eq', value: 'temperature' },
    { field: 'value', operator: 'gt', value: 40 },
  ],
};

const conditions = [
  { label: '简单条件', example: { field: 'key', operator: 'eq', value: 'temperature' } },
  { label: '全部满足', example: temperatureCondition },
  {
    label: '任一满足与取反',
    example: {
      or: [
        { field: 'device_id', operator: 'startswith', value: 'sensor_' },
        { not: { field: 'key', operator: 'eq', value: 'heartbeat' } },
      ],
    },
  },
  { label: '表达式', example: { type: 'expression', expression: "key == 'temperature' && value > 40" } },
];

const operators = [
  ['eq / ne', '等于 / 不等于。省略 operator 时按 eq 比较'],
  ['gt / gte / lt / lte', '大于 / 大于等于 / 小于 / 小于等于'],
  ['contains / startswith / endswith', '包含 / 以指定字符串开头 / 以指定字符串结尾'],
  ['regex', '匹配正则表达式'],
];

const actions = {
  alert: {
    type: 'alert',
    config: {
      level: 'warning',
      message: '{{.DeviceID}} 温度过高：{{.Value}} °C',
      for: '30s',
      resolve_on_recover: true,
    },
  },
  filter: { type: 'filter', config: { type: 'range', min: -40, max: 85 } },
  transform: {
    type: 'transform',
    config: {
      type: 'unit_convert',
      parameters: { from: 'F', to: 'C' },
      output_key: 'temperature_c',
      precision: 1,
    },
  },
  aggregate: {
    type: 'aggregate',
    config: {
      window_type: 'count',
      window_size: 10,
      functions: ['avg', 'max'],
      output_key: '{{.Key}}_10pts',
      forward: true,
    },
  },
  forward: { type: 'forward', config: { subject: 'iot.processed.temperature' }, timeout: '5s', retry: 2 },
  write: {
    type: 'write',
    config: { device_id: 'fan_1', key: 'speed_percent', value_from_point: true, throttle: '10s', timeout: '5s' },
  },
};

const samples = [
  {
    title: '持续高温告警',
    description: '只处理 temperature 点位。温度连续超过 40 °C 达 30 秒后触发告警，之后在条件恢复时自动解决。',
    rule: {
      id: 'help_temperature_alert',
      name: '持续高温告警',
      enabled: false,
      conditions: temperatureCondition,
      actions: [actions.alert],
    },
  },
  {
    title: '位置与速度告警',
    description: '先匹配 location 类型的数据点，再检查速度。定位速度的单位为 km/h。',
    rule: {
      id: 'help_location_alert',
      name: '位置与速度告警',
      enabled: false,
      conditions: {
        and: [
          { field: 'type', operator: 'eq', value: 'location' },
          { type: 'expression', expression: 'value.latitude > 39.9 && value.speed > 80' },
        ],
      },
      actions: [{
        type: 'alert',
        config: {
          level: 'warning',
          message: '{{.DeviceID}} 速度 {{.value.speed}} km/h，纬度 {{.value.latitude}}',
          throttle: '2m',
        },
      }],
    },
  },
  {
    title: '先聚合，再告警',
    description: '累计 10 个温度点后，每来一个新点就计算最近 10 点。最大值超过 40 °C 时告警，告警消息里的平均值来自聚合结果点。',
    rule: {
      id: 'help_aggregate_alert',
      name: '温度窗口告警',
      enabled: false,
      conditions: { field: 'key', operator: 'eq', value: 'temperature' },
      actions: [
        actions.aggregate,
        {
          type: 'alert',
          config: {
            level: 'warning',
            condition: { field: 'agg_max', operator: 'gt', value: 40 },
            message: '{{.DeviceID}} 最近 10 点最高温度超过 40 °C，平均值 {{.Value}} °C',
            resolve_on_recover: true,
          },
        },
      ],
    },
  },
  {
    title: '先转换，再写入设备',
    description: '把 0–1 的设定值换算为 0–100 的百分比。启用前，将源和目标替换成实际点位，并在设备管理页确认目标可写。',
    rule: {
      id: 'help_convert_then_write',
      name: '转换风扇速度设定值',
      enabled: false,
      conditions: {
        and: [
          { field: 'device_id', operator: 'eq', value: 'controller_1' },
          { field: 'key', operator: 'eq', value: 'fan_speed_ratio' },
        ],
      },
      actions: [
        { type: 'filter', config: { type: 'range', min: 0, max: 1 } },
        { type: 'transform', config: { type: 'scale', parameters: { factor: 100 }, output_key: 'fan_speed_percent' } },
        actions.write,
      ],
    },
  },
];

const compositeFields = [
  ['location', 'value.latitude、value.longitude、value.speed'],
  ['vector3d', 'value.x、value.y、value.z、value.magnitude'],
  ['color', 'value.r、value.g、value.b、value.hue'],
  ['vector', 'value.dimension、value.length'],
  ['array', 'value.size、value.length'],
  ['matrix', 'value.rows、value.cols'],
  ['timeseries', 'value.length、value.unit'],
];

const aggregateFunctions = [
  ['基础统计', 'count, sum, avg, min, max, median, first, last, stddev, variance'],
  ['分布与百分位数', 'volatility, cv, p25, p50, p75, p90, p95, p99'],
  ['数据质量', 'null_rate, completeness, outlier_count'],
  ['变化检测', 'change, change_rate'],
  ['阈值计数', 'above_count, below_count, in_range_count'],
];

function ConfigExample({ value }: { value: object }) {
  return (
    <pre style={{
      margin: 0,
      padding: 12,
      overflowX: 'auto',
      background: 'var(--canvas, #f1f5f9)',
      borderRadius: 8,
      fontSize: 12,
    }}>
      <code>{JSON.stringify(value, null, 2)}</code>
    </pre>
  );
}

function ReferenceList({ entries }: { entries: string[][] }) {
  return (
    <dl>
      {entries.map(([key, detail]) => (
        <div key={key} style={{ marginBottom: 8 }}>
          <dt><Text code>{key}</Text></dt>
          <dd style={{ marginInlineStart: 0, overflowWrap: 'anywhere' }}>{detail}</dd>
        </div>
      ))}
    </dl>
  );
}

const actionHelp: { name: string; type: keyof typeof actions; description: ReactNode }[] = [
  {
    name: '告警',
    type: 'alert',
    description: <>
      <Paragraph>可用级别包括 <Text code>info</Text>、<Text code>warning</Text>、<Text code>error</Text> 和 <Text code>critical</Text>。可用 <Text code>condition</Text> 对动作收到的数据点再判断一次，支持条件对象和表达式字符串。</Paragraph>
      <ReferenceList entries={[
        ['throttle / for', '同一规则、设备和点位的告警间隔 / 条件必须持续成立的时间。可填 30s、5m 或秒数。'],
        ['resolve_on_recover', '条件恢复时发出恢复事件，Web 中的对应告警自动解决。配置 for 或启用自动恢复后，同一次异常只触发一次。'],
        ['notify / channels', 'notify 填 Web 告警管理中的渠道名称或 ID。channels 配置由规则引擎直接发送的渠道，可用 console、webhook、nats、email、sms，后四种需要相关连接配置。'],
        ['message', '支持 {{.DeviceID}}、{{.Key}}、{{.Value}}、{{.RuleID}}、{{.RuleName}}、{{.Type}}、{{.Timestamp}}。嵌套值用 {{.value.speed}}，标签用 {{.Tags.site}}。'],
      ]} />
    </>,
  },
  {
    name: '转换',
    type: 'transform',
    description: <Paragraph>
      常用类型包括 <Text code>scale</Text>、<Text code>offset</Text>、<Text code>unit_convert</Text>、<Text code>expression</Text> 和 <Text code>lookup</Text>。转换参数放在 <Text code>parameters</Text> 中。转换结果交给下一动作，发布主题默认为 <Text code>transformed.&lt;设备&gt;.&lt;键&gt;</Text>，可用 <Text code>publish_subject</Text> 指定。
    </Paragraph>,
  },
  {
    name: '过滤',
    type: 'filter',
    description: <Paragraph>
      <Text code>range</Text> 过滤范围外的值，<Text code>duplicate</Text> 过滤窗口内的重复数据，<Text code>rate_limit</Text> 限制速率。还支持 <Text code>threshold</Text>、<Text code>pattern</Text>、<Text code>null</Text>、<Text code>quality</Text>、<Text code>time_window</Text>、<Text code>change_rate</Text>、<Text code>statistical_anomaly</Text> 和 <Text code>consecutive</Text>。参数可直接放在 <Text code>config</Text> 或 <Text code>parameters</Text> 中。
    </Paragraph>,
  },
  {
    name: '聚合',
    type: 'aggregate',
    description: <>
      <Paragraph><Text code>count</Text> 按最近 N 个点滑动统计，<Text code>window_size: 0</Text> 为累积模式。<Text code>time</Text> 用 <Text code>window</Text> 指定时长，例如 <Text code>5m</Text>，随新数据计算最近一段时间的统计。默认按设备和键分组，可用 <Text code>group_by</Text> 指定分组。</Paragraph>
      <Paragraph>结果点的 <Text code>value</Text> 是 <Text code>functions</Text> 中第一个产出结果的函数值，其余结果也保存在 <Text code>agg_&lt;函数名&gt;</Text> 标签中。启用 <Text code>forward</Text> 后，主结果发布到 <Text code>iot.rules.aggregate.&lt;设备&gt;.&lt;输出键&gt;</Text>，其余函数使用带函数名后缀的输出键。设置 <Text code>forward_all_functions: false</Text> 可只发布主结果。</Paragraph>
    </>,
  },
  {
    name: '转发',
    type: 'forward',
    description: <Paragraph>
      将当前数据点和规则信息发布到 NATS。<Text code>subject</Text> 可填写固定主题，省略时使用 <Text code>iot.rules.forward.&lt;设备&gt;.&lt;键&gt;</Text>。发布主题须使用确切名称。要发往 MQTT、数据库等外部系统，可配置北向连接器订阅对应主题。
    </Paragraph>,
  },
  {
    name: '写入设备',
    type: 'write',
    description: <>
      <Paragraph>目标点位必须在适配器中配置为 <Text code>writable: true</Text>。动作在后台排队，可在设备管理的「控制记录」查看设备应答和读回结果。包含写入动作的规则须由管理员创建、编辑或启用。</Paragraph>
      <ReferenceList entries={[
        ['device_id / key / adapter', '前两项指定目标设备和点位，可用 {{device_id}} 与 {{key}} 引用本动作输入点。存在同名目标时用 adapter 指定适配器。'],
        ['value / value_expression / value_from_point', '三选一。可填写固定值、用表达式计算输入点的值，或设置 value_from_point: true 直接写入输入值。'],
        ['reset_value / on_change', '规则求值不匹配时写入 reset_value，使用前请用条件限定源设备和点位。on_change 默认只在目标值和上次成功写入值不同时写入。'],
        ['throttle / config.timeout', '同一目标的最小写入间隔 / 单次写入超时，超时默认为 10s。'],
      ]} />
    </>,
  },
];

export default function RuleHelp({ visible, onClose }: RuleHelpProps) {
  return (
    <Drawer title="规则配置帮助" width="min(760px, 100vw)" open={visible} onClose={onClose}>
      <Collapse defaultActiveKey={['pipeline']} items={[
        {
          key: 'pipeline',
          label: '配置规则与动作顺序',
          children: <>
            <Paragraph>先用条件选出要处理的数据点，再按执行顺序添加动作。规则文件须包含唯一的 <Text code>id</Text>、名称、条件和至少一个动作。同一数据点匹配多条规则时，优先级数值较大的规则先执行。</Paragraph>
            <ul style={{ paddingInlineStart: 20 }}>
              <li><Text code>filter</Text> 判定过滤时，后面的动作全部跳过。</li>
              <li><Text code>transform</Text> 将转换后的数据点交给下一步。</li>
              <li><Text code>aggregate</Text> 产出结果后将聚合点交给下一步，窗口未产出时停止。</li>
              <li><Text code>alert</Text>、<Text code>forward</Text>、<Text code>write</Text> 使用当前输入点，后续动作仍收到该点。</li>
            </ul>
            <Paragraph>单个动作执行失败时，引擎记录失败并继续处理后续动作。需要按转换值写设备时，配置规则前请先核对转换公式和目标点位。</Paragraph>
          </>,
        },
        {
          key: 'conditions',
          label: '条件、字段与操作符',
          children: <>
            <Paragraph>常用字段为 <Text code>device_id</Text>、<Text code>key</Text>、<Text code>value</Text>、<Text code>type</Text>、<Text code>timestamp</Text> 和 <Text code>tags.&lt;名称&gt;</Text>。引用缺失标签会导致条件求值失败。表达式可使用 <Text code>quality</Text> 和 <Text code>num_value</Text>，筛选数据类型时请使用简单条件的 <Text code>type</Text> 字段。</Paragraph>
            <ReferenceList entries={operators} />
            <Paragraph>用 <Text code>and</Text>、<Text code>or</Text> 数组和 <Text code>not</Text> 对象组合条件。复杂比较可用 <Text code>expression</Text>，支持 <Text code>&amp;&amp;</Text>、<Text code>||</Text>、数学运算以及 <Text code>abs()</Text>、<Text code>contains()</Text> 等函数。<Text code>lua</Text> 条件会被校验拒绝。</Paragraph>
            <Space direction="vertical" style={{ width: '100%' }}>
              {conditions.map(({ label, example }) => (
                <Card key={label} title={label} size="small"><ConfigExample value={example} /></Card>
              ))}
            </Space>
          </>,
        },
        {
          key: 'composite',
          label: '复合数据字段',
          children: <>
            <Paragraph>条件中通过 <Text code>value.&lt;字段&gt;</Text> 访问复合值。先限定数据点类型，再判断该类型的字段，可避免其他类型的数据进入求值。</Paragraph>
            <ReferenceList entries={compositeFields} />
          </>,
        },
        {
          key: 'actions',
          label: '动作参数与示例',
          children: <Space direction="vertical" style={{ width: '100%' }}>
            {actionHelp.map(({ name, type, description }) => (
              <Card key={type} title={<><Tag>{type}</Tag>{name}</>} size="small">
                {description}
                <ConfigExample value={actions[type]} />
              </Card>
            ))}
          </Space>,
        },
        {
          key: 'functions',
          label: '聚合函数',
          children: <>
            <Paragraph>支持 26 种聚合函数，<Text code>mean</Text>、<Text code>average</Text> 是 <Text code>avg</Text> 的别名，<Text code>std</Text> 是 <Text code>stddev</Text> 的别名。</Paragraph>
            <ReferenceList entries={aggregateFunctions} />
            <Paragraph>为阈值计数配置 <Text code>upper_limit</Text> 和/或 <Text code>lower_limit</Text>，为 <Text code>outlier_count</Text> 配置 <Text code>outlier_threshold</Text>。</Paragraph>
          </>,
        },
        {
          key: 'execution',
          label: '超时、重试与规则事件',
          children: <>
            <Paragraph><Text code>alert</Text> 和 <Text code>forward</Text> 支持动作顶层的 <Text code>timeout</Text>、<Text code>async</Text>。内置动作中仅 <Text code>forward</Text> 支持正数 <Text code>retry</Text>（最多 10 次）。写入超时使用 <Text code>write.config.timeout</Text>。</Paragraph>
            <Paragraph><Text code>iot.rules.matched</Text> 由 <Text code>rule_engine.matched_events</Text> 控制，可设为 <Text code>all</Text>、<Text code>sampled</Text> 或 <Text code>off</Text>。详细的求值与执行事件默认关闭，由 <Text code>rule_engine.publish_rule_events</Text> 开启。</Paragraph>
          </>,
        },
        {
          key: 'examples',
          label: '完整规则示例',
          children: <>
            <Paragraph>示例默认停用。Web 的 JSON 编辑模式分别填写条件和动作，可从示例中取出 <Text code>conditions</Text> 和 <Text code>actions</Text>。</Paragraph>
            <Space direction="vertical" style={{ width: '100%' }}>
              {samples.map(({ title, description, rule }) => (
                <Card key={rule.id} title={title} size="small">
                  <Paragraph>{description}</Paragraph>
                  <ConfigExample value={rule} />
                </Card>
              ))}
            </Space>
          </>,
        },
      ]} />
    </Drawer>
  );
}
