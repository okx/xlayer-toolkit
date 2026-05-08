global:
  scrape_interval: 15s
  evaluation_interval: 15s

scrape_configs:
  - job_name: 'prometheus'
    static_configs:
      - targets: ['localhost:9090']

  - job_name: 'op-node'
    static_configs:
      - targets: ['op-node:7300']
    metrics_path: /metrics

  - job_name: '{{EL_JOB_NAME}}'
    static_configs:
      - targets: ['{{EL_TARGET}}']
    metrics_path: {{EL_METRICS_PATH}}

  - job_name: 'node-exporter'
    static_configs:
      - targets: ['node-exporter:9100']
    metrics_path: /metrics
