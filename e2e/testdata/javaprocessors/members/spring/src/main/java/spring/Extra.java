package spring;

import org.springframework.boot.context.properties.ConfigurationProperties;

@ConfigurationProperties("extra")
public class Extra {
    private int size;

    public int getSize() {
        return size;
    }

    public void setSize(int size) {
        this.size = size;
    }
}
