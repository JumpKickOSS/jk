package spring;

import org.springframework.boot.context.properties.ConfigurationProperties;

@ConfigurationProperties("bean")
@lombok.Data
public class Bean {
    private String name;
}
