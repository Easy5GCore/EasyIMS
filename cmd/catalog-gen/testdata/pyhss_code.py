        self.workerPoolSize = int(config.get('hss', {}).get('diameter_service_workers', 10))
        self.redisUseUnixSocket = config.get('redis', {}).get('useUnixSocket', False)
            georedEnabled = config.get('geored', {}).get('enabled', False)
            if config.get('geored', {}).get('enabled', False):
        if not config.get('geored', {}).get('enabled'):
        self.georedEnabled = config.get('geored', {}).get('enabled', True)
paginatorParser.add_argument('page_size', type=int, required=False, default=config['api'].get('page_size', 100), help='Number of items per page for pagination')
